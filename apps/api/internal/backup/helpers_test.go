package backup

import (
	"encoding/base64"
	"io"
	"log/slog"
	"strconv"
)

func itoa(n int64) string   { return strconv.FormatInt(n, 10) }
func b64(b []byte) string   { return base64.RawURLEncoding.EncodeToString(b) }
func unb64(s string) []byte { b, _ := base64.RawURLEncoding.DecodeString(s); return b }
func newTextLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
}
