package platform

import (
	"context"
	"errors"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/kyc"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Terms is the part of the kyc module that lists and publishes the terms customers accept. kyc.TermsBook is it.
type Terms interface {
	List(ctx context.Context) ([]kyc.PublishedTerms, error)
	Publish(ctx context.Context, version, link string,
		record func(ctx context.Context, tx pgx.Tx, id int64) error) (kyc.PublishedTerms, error)
}

type termsJSON struct {
	Version     string    `json:"version"`
	URL         string    `json:"body_url"`
	PublishedAt time.Time `json:"published_at"`
}

func toTermsJSON(t kyc.PublishedTerms) termsJSON {
	return termsJSON{Version: t.Version, URL: t.URL, PublishedAt: t.PublishedAt.UTC()}
}

func (s *Service) listTerms(c fiber.Ctx) error {
	rows, err := s.Terms.List(c.Context())
	if err != nil {
		return s.fail(c, err)
	}
	items := make([]termsJSON, 0, len(rows))
	for _, t := range rows {
		items = append(items, toTermsJSON(t))
	}
	return c.JSON(fiber.Map{"items": items})
}

func (s *Service) publishTerms(c fiber.Ctx) error {
	var in struct {
		Version string `json:"version"`
		URL     string `json:"body_url"`
	}
	if c.Bind().JSON(&in) != nil || in.Version == "" || in.URL == "" {
		return txhttp.BadBody(c)
	}
	by, ip := adminFrom(c), c.IP()
	t, err := s.Terms.Publish(c.Context(), in.Version, in.URL, func(ctx context.Context, tx pgx.Tx, id int64) error {
		return s.Auth.AuditPlatform(ctx, tx, by, "terms_published", "terms_version", id, ip,
			map[string]any{"version": in.Version, "body_url": in.URL})
	})
	switch {
	case errors.Is(err, kyc.ErrTermsExists):
		return httpx.Error(c, fiber.StatusConflict, "terms_exists", "this version is already published and cannot be changed")
	case errors.Is(err, kyc.ErrTermsVersion):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "version must be 1 to 50 letters, digits, dots or dashes")
	case errors.Is(err, kyc.ErrTermsURL):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "body_url must be an https link")
	case err != nil:
		return s.fail(c, err)
	}
	return c.Status(fiber.StatusCreated).JSON(toTermsJSON(t))
}
