// Package httpx holds small helpers shared by HTTP handlers.
package httpx

import "github.com/gofiber/fiber/v3"

type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error writes the standard error envelope.
func Error(c fiber.Ctx, status int, code, message string) error {
	return c.Status(status).JSON(errorBody{Error: errorDetail{Code: code, Message: message}})
}
