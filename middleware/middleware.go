package middleware

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"kosku-api/helper"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/fiber/v2/middleware/cors"
	"github.com/gofiber/fiber/v2/middleware/helmet"
	"github.com/gofiber/fiber/v2/middleware/recover"
	"github.com/gofiber/fiber/v2/middleware/requestid"
)

type Logger interface {
	Info(msg string, args ...any)
	Warn(msg string, args ...any)
	Error(msg string, args ...any)
}

func Register(app *fiber.App, logger Logger, allowedOrigins, appEnv string) {
	app.Use(requestid.New())
	app.Use(recover.New())
	app.Use(helmet.New())
	app.Use(corsPolicy(allowedOrigins, appEnv, logger))
	if logger != nil {
		app.Use(RequestLogger(logger))
	}
}

func corsPolicy(allowedOrigins, appEnv string, logger Logger) func(*fiber.Ctx) error {
	if strings.TrimSpace(allowedOrigins) == "" {
		if strings.EqualFold(strings.TrimSpace(appEnv), "production") {
			if logger != nil {
				logger.Warn("ALLOWED_ORIGINS kosong pada production; CORS dinonaktifkan")
			}
			return cors.New(cors.Config{
				AllowOriginsFunc: func(string) bool { return false },
				AllowMethods:     "GET,POST,PUT,PATCH,DELETE,OPTIONS",
				AllowHeaders:     "Origin,Content-Type,Accept,Authorization",
			})
		}
		allowedOrigins = "*"
	}
	if strings.EqualFold(strings.TrimSpace(appEnv), "production") {
		for _, origin := range strings.Split(allowedOrigins, ",") {
			if strings.TrimSpace(origin) == "*" {
				if logger != nil {
					logger.Warn("ALLOWED_ORIGINS wildcard ditolak pada production; CORS dinonaktifkan")
				}
				return cors.New(cors.Config{
					AllowOriginsFunc: func(string) bool { return false },
					AllowMethods:     "GET,POST,PUT,PATCH,DELETE,OPTIONS",
					AllowHeaders:     "Origin,Content-Type,Accept,Authorization",
				})
			}
		}
	}
	return cors.New(cors.Config{
		AllowOrigins: allowedOrigins,
		AllowMethods: "GET,POST,PUT,PATCH,DELETE,OPTIONS",
		AllowHeaders: "Origin,Content-Type,Accept,Authorization",
	})
}

func RequestLogger(logger Logger) func(*fiber.Ctx) error {
	return func(c *fiber.Ctx) error {
		start := time.Now()

		err := c.Next()

		requestID, _ := c.Locals("requestid").(string)
		status := c.Response().StatusCode()
		if err != nil {
			var appErr *helper.AppError
			if errors.As(err, &appErr) {
				status = appErr.Status
			} else {
				status = fiber.StatusInternalServerError
			}
		}

		duration := time.Since(start)
		msg := "method=" + c.Method() + " path=" + c.Path() + " status=" + strconv.Itoa(status) + " ip=" + c.IP() + " req_id=" + requestID + " duration=" + duration.String()
		if user, ok := helper.CurrentUser(c); ok {
			msg += " role=" + user.Role
		}

		if status >= fiber.StatusInternalServerError {
			logger.Error("HTTP request: %s", msg)
		} else {
			logger.Info("HTTP request: %s", msg)
		}

		return err
	}
}

var bodyMethods = map[string]bool{
	fiber.MethodPost:  true,
	fiber.MethodPut:   true,
	fiber.MethodPatch: true,
}

func RequireJSON(c *fiber.Ctx) error {
	if bodyMethods[c.Method()] {
		ct := c.Get("Content-Type")
		if !strings.HasPrefix(ct, fiber.MIMEApplicationJSON) {
			return helper.UnsupportedMediaType("Content-Type harus application/json")
		}
	}
	return c.Next()
}
