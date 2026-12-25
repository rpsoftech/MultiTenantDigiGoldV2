package main

import "github.com/gofiber/fiber/v3"

func serverListenConfig() fiber.ListenConfig {
	return fiber.ListenConfig{DisableStartupMessage: true}
}
