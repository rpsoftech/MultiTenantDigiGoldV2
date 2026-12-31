package vendorapp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// HTTPForwarder pushes published rates to the platform rate service (POST /internal/rates).
type HTTPForwarder struct {
	URL    string // base URL of the rate service
	Token  string // the rate service's X-Internal-Token
	Client *http.Client
}

// Forward sends one rate. A non 2xx answer is an error.
func (f HTTPForwarder) Forward(ctx context.Context, r Rate) error {
	body, _ := json.Marshal(map[string]any{"metal": r.Metal, "rate_paise_g": r.RatePaiseG, "as_of": r.AsOf})
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, f.URL+"/internal/rates", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Internal-Token", f.Token)
	c := f.Client
	if c == nil {
		c = http.DefaultClient
	}
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("rate service: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("rate service answered %d", resp.StatusCode)
	}
	return nil
}
