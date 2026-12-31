package kyc

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/kyc/kycdb"
)

// Errors of publishing terms.
var (
	ErrTermsExists  = errors.New("kyc: this terms version is already published")
	ErrTermsVersion = errors.New("kyc: invalid terms version")
	ErrTermsURL     = errors.New("kyc: invalid terms link")
)

const maxTermsURL = 500

var termsVersionPattern = regexp.MustCompile(`^[A-Za-z0-9.-]+$`)

// PublishedTerms is one published terms version.
type PublishedTerms struct {
	Version     string
	URL         string
	PublishedAt time.Time
}

// TermsBook lists and publishes the terms customers accept. terms_versions is shared by all tenants, so it needs no
// tenant and no KYC provider. A published version is never changed: there is no way to edit or delete one.
type TermsBook struct {
	DB *db.Pool
}

// List returns every published version, the current one first.
func (b TermsBook) List(ctx context.Context) ([]PublishedTerms, error) {
	var out []PublishedTerms
	err := b.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := kycdb.New(tx).ListTerms(ctx)
		if err != nil {
			return fmt.Errorf("kyc: list terms: %w", err)
		}
		out = make([]PublishedTerms, 0, len(rows))
		for _, r := range rows {
			out = append(out, PublishedTerms{Version: r.Version, URL: r.BodyUrl, PublishedAt: r.PublishedAt})
		}
		return nil
	})
	return out, err
}

// Publish makes version the current terms at once. record writes the audit row in the same transaction: without it
// nothing is published.
func (b TermsBook) Publish(ctx context.Context, version, link string,
	record func(ctx context.Context, tx pgx.Tx, id int64) error) (PublishedTerms, error) {
	if len(version) > maxTermsVersion || !termsVersionPattern.MatchString(version) {
		return PublishedTerms{}, ErrTermsVersion
	}
	if !validTermsURL(link) {
		return PublishedTerms{}, ErrTermsURL
	}
	out := PublishedTerms{Version: version, URL: link}
	err := b.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		row, err := kycdb.New(tx).InsertTerms(ctx, kycdb.InsertTermsParams{Version: version, BodyUrl: link})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTermsExists
		}
		if err != nil {
			return fmt.Errorf("kyc: publish terms: %w", err)
		}
		out.PublishedAt = row.PublishedAt
		return record(ctx, tx, row.ID)
	})
	if err != nil {
		return PublishedTerms{}, err
	}
	return out, nil
}

// validTermsURL accepts a plain https link: it is shown to every customer as the thing they agree to.
func validTermsURL(link string) bool {
	if len(link) > maxTermsURL || strings.ContainsFunc(link, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) {
		return false
	}
	u, err := url.Parse(link)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil
}
