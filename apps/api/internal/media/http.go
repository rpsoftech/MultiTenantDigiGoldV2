package media

import (
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/google/uuid"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// path is where a picture is read. It is under /v1 because the proxy sends only those paths to the api.
const path = "/media/"

// PublicRoutes mounts the read of a picture. The tenant comes from the request domain.
//
//	GET /media/:uuid
func PublicRoutes(r fiber.Router, svc *Service, log *slog.Logger) {
	h := handlers{svc: svc, log: log}
	r.Get(path+":uuid", h.read)
}

// AdminRoutes mounts the upload for those who may edit the page config: the shop owner.
//
//	GET  /admin/media   whether upload is on, its limit, and the shop's pictures
//	POST /admin/media   the picture itself as the body
func AdminRoutes(r fiber.Router, svc *Service, a *auth.Service, log *slog.Logger) {
	h := handlers{svc: svc, log: log}
	uploads := svc.Uploads
	if uploads == 0 {
		uploads = DefaultUploads
	}
	// Counted per shop and in this process, after sign in, so nobody else can use up a shop's turns.
	limit := limiter.New(limiter.Config{
		Max: uploads, Expiration: UploadWindow,
		KeyGenerator: func(c fiber.Ctx) string {
			t, _ := tenancy.FromContext(c.Context())
			return t.UUID
		},
		LimitReached: func(c fiber.Ctx) error {
			return httpx.Error(c, fiber.StatusTooManyRequests, "rate_limited", "too many uploads, try again later")
		},
	})
	g := r.Group("/admin/media", a.RequireAuth(), a.RequireRole(auth.RoleOwner))
	g.Get("", h.list)
	g.Post("", limit, h.upload)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type fileJSON struct {
	UUID        string    `json:"uuid"`
	URL         string    `json:"url"`
	ContentType string    `json:"content_type"`
	SizeBytes   int64     `json:"size_bytes"`
	Width       int       `json:"width"`
	Height      int       `json:"height"`
	CreatedAt   time.Time `json:"created_at"`
}

func toJSON(f File) fileJSON {
	return fileJSON{UUID: f.UUID, URL: "/v1" + path + f.UUID, ContentType: f.ContentType, SizeBytes: f.Size,
		Width: f.Width, Height: f.Height, CreatedAt: f.CreatedAt}
}

func (h handlers) list(c fiber.Ctx) error {
	files, err := h.svc.List(c.Context())
	if err != nil {
		return txhttp.Internal(c, h.log, err)
	}
	items := make([]fileJSON, 0, len(files))
	for _, f := range files {
		items = append(items, toJSON(f))
	}
	return c.JSON(fiber.Map{"enabled": h.svc.Enabled(), "max_bytes": MaxUploadBytes, "items": items})
}

// upload takes the picture as the whole body. The body is read as it was sent: an encoded one is not unpacked, so a
// small request cannot grow past the limit.
func (h handlers) upload(c fiber.Ctx) error {
	p, _ := auth.PrincipalFrom(c.Context())
	f, created, err := h.svc.Upload(c.Context(), Actor{StaffID: p.StaffID, IP: c.IP()}, c.BodyRaw())
	switch {
	case err == nil:
		status := fiber.StatusOK
		if created {
			status = fiber.StatusCreated
		}
		return c.Status(status).JSON(toJSON(f))
	case errors.Is(err, ErrOff):
		return httpx.Error(c, fiber.StatusServiceUnavailable, "upload_off", "upload is not set up on this server")
	case errors.Is(err, ErrNotImage):
		return httpx.Error(c, fiber.StatusUnsupportedMediaType, "not_an_image", "send a PNG, JPEG or WebP picture")
	case errors.Is(err, ErrTooLarge):
		return httpx.Error(c, fiber.StatusRequestEntityTooLarge, "image_too_large", "the picture file is over 2 MB")
	case errors.Is(err, ErrDimensions):
		return httpx.Error(c, fiber.StatusBadRequest, "image_dimensions", "the picture is over 4096 pixels wide or high")
	case errors.Is(err, ErrFull):
		return httpx.Error(c, fiber.StatusConflict, "media_limit", "this shop has no room for more pictures")
	}
	return txhttp.Internal(c, h.log, err)
}

// read serves a picture to anyone on the shop's domain. The headers keep a browser from treating it as anything but a
// picture, and since an address never gets other bytes it may be kept for good.
func (h handlers) read(c fiber.Ctx) error {
	id, err := uuid.Parse(c.Params("uuid"))
	if err != nil {
		return txhttp.NotFound(c)
	}
	contentType, body, err := h.svc.Open(c.Context(), id.String())
	if errors.Is(err, ErrNotFound) {
		return txhttp.NotFound(c)
	}
	if err != nil {
		return txhttp.Internal(c, h.log, err)
	}
	c.Set(fiber.HeaderContentType, contentType)
	c.Set(fiber.HeaderXContentTypeOptions, "nosniff")
	c.Set(fiber.HeaderContentSecurityPolicy, "default-src 'none'; sandbox")
	c.Set(fiber.HeaderContentDisposition, "inline")
	c.Set(fiber.HeaderCacheControl, "public, max-age=31536000, immutable")
	return c.Send(body)
}
