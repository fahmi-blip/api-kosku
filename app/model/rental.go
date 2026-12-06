package model

import "time"

const (
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusRejected  = "rejected"
	StatusCancelled = "cancelled"

	MaxRentalDurationMonths  = 12
	MaxPendingRentalsPerUser = 3
)

type Rental struct {
	ID             uint      `json:"id"`
	UserID         uint      `json:"user_id"`
	RoomID         uint      `json:"room_id"`
	StartDate      time.Time `json:"start_date"`
	DurationMonths int       `json:"duration_months"`
	Status         string    `json:"status"`
	CreatedAt      time.Time `json:"created_at"`

	User User `json:"user,omitempty"`
	Room Room `json:"room,omitempty"`
}

type RentalRequest struct {
	RoomID         uint   `json:"room_id"`
	StartDate      string `json:"start_date"`
	DurationMonths int    `json:"duration_months"`
}

type RentalResponse struct {
	ID             uint          `json:"id"`
	UserID         uint          `json:"user_id"`
	RoomID         uint          `json:"room_id"`
	StartDate      string        `json:"start_date"`
	DurationMonths int           `json:"duration_months"`
	Status         string        `json:"status"`
	CreatedAt      time.Time     `json:"created_at"`
	User           *UserResponse `json:"user,omitempty"`
	Room           *RoomResponse `json:"room,omitempty"`
}
