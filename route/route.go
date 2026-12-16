package route

import (
	"kosku-api/app/service"
	"kosku-api/helper"
	"kosku-api/middleware"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/gofiber/swagger"
)

type Dependencies struct {
	JWT           *helper.JWTManager
	Permissions   *helper.PermissionSet
	AuthService   service.AuthService
	RoomService   service.RoomService
	RentalService service.RentalService
	EnableSwagger bool
}

func Register(app *fiber.App, deps Dependencies) {
	if deps.EnableSwagger {
		app.Get("/swagger/*", swagger.HandlerDefault)
	}

	api := app.Group("/api/v1")

	api.Get("/health", func(c *fiber.Ctx) error {
		return helper.Ok(c, fiber.StatusOK, "server berjalan", nil)
	})

	// --- Auth ---
	auth := api.Group("/auth")
	auth.Post("/register", middleware.RequireJSON, middleware.RateLimiter(5, time.Minute), deps.AuthService.Register)
	auth.Post("/login", middleware.RequireJSON, middleware.LoginRateLimiter(), deps.AuthService.Login)
	auth.Post("/refresh", middleware.RequireJSON, middleware.RateLimiter(10, time.Minute), deps.AuthService.Refresh)
	auth.Post("/logout", middleware.RequireAuth(deps.JWT), deps.AuthService.Logout)
	auth.Get("/me", middleware.RequireAuth(deps.JWT), deps.AuthService.Me)

	// --- Rooms ---
	rooms := api.Group("/rooms")
	rooms.Get("/", middleware.RequireAuth(deps.JWT), middleware.RequirePermission(deps.Permissions, "room:read"), deps.RoomService.GetAll)
	rooms.Get("/available", deps.RoomService.GetAvailable)
	rooms.Get("/:id", middleware.RequireAuth(deps.JWT), middleware.RequirePermission(deps.Permissions, "room:read"), deps.RoomService.GetByID)
	rooms.Post("/", middleware.RequireJSON, middleware.RequireAuth(deps.JWT), middleware.RequirePermission(deps.Permissions, "room:create"), deps.RoomService.Create)
	rooms.Put("/:id", middleware.RequireJSON, middleware.RequireAuth(deps.JWT), middleware.RequirePermission(deps.Permissions, "room:update"), deps.RoomService.Update)
	rooms.Delete("/:id", middleware.RequireAuth(deps.JWT), middleware.RequirePermission(deps.Permissions, "room:delete"), deps.RoomService.Delete)

	// --- Rentals ---
	rentals := api.Group("/rentals", middleware.RequireAuth(deps.JWT))
	rentals.Post("/", middleware.RequireJSON, middleware.RateLimiter(10, time.Minute), middleware.RequirePermission(deps.Permissions, "rental:apply"), deps.RentalService.Apply)
	rentals.Get("/", middleware.RequirePermission(deps.Permissions, "rental:read"), deps.RentalService.GetAll)
	rentals.Get("/:id/logs", middleware.RequirePermission(deps.Permissions, "rental:read"), deps.RentalService.GetLogs)
	rentals.Patch("/:id/approve", middleware.RateLimiter(10, time.Minute), middleware.RequirePermission(deps.Permissions, "rental:approve"), deps.RentalService.Approve)
	rentals.Patch("/:id/reject", middleware.RateLimiter(10, time.Minute), middleware.RequirePermission(deps.Permissions, "rental:reject"), deps.RentalService.Reject)
	rentals.Patch("/:id/cancel", middleware.RateLimiter(10, time.Minute), middleware.RequirePermission(deps.Permissions, "rental:cancel"), deps.RentalService.Cancel)
}
