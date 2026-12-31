package server_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

func TestAccessLogRecordsTheStatusTheClientGot(t *testing.T) {
	var buf bytes.Buffer
	app := mustNew(t, server.Deps{Logger: slog.New(slog.NewJSONHandler(&buf, nil)), DB: pinger{},
		Resolver: &tenancy.Resolver{Store: memStore{}}})
	app.Get("/ok", func(c fiber.Ctx) error { return c.SendStatus(fiber.StatusCreated) })
	app.Get("/fail", func(fiber.Ctx) error { return errors.New("broken") })
	app.Get("/refused", func(fiber.Ctx) error { return fiber.NewError(fiber.StatusTeapot, "no") })
	app.Get("/boom", func(fiber.Ctx) error { panic("boom") })

	for _, tc := range []struct {
		method, path string
		want         int
	}{
		{"GET", "/ok", 201},
		{"GET", "/nowhere", 404},
		{"POST", "/ok", 405},
		{"GET", "/fail", 500},
		{"GET", "/refused", 418},
		{"GET", "/boom", 500},
	} {
		buf.Reset()
		code, _ := do(t, app, tc.method, "any.test", tc.path)
		logged := 0
		for dec := json.NewDecoder(bytes.NewReader(buf.Bytes())); dec.More(); {
			var line struct {
				Msg    string `json:"msg"`
				Status int    `json:"status"`
			}
			if err := dec.Decode(&line); err != nil {
				t.Fatal(err)
			}
			if line.Msg == "request" {
				logged = line.Status
			}
		}
		if code != tc.want || logged != tc.want {
			t.Errorf("%s %s: answered %d, logged %d, want %d", tc.method, tc.path, code, logged, tc.want)
		}
	}
}
