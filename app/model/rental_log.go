package model

import "time"

type RentalStatusLog struct {
	ID         uint      `json:"id"`
	RentalID   uint      `json:"rental_id"`
	ActorID    uint      `json:"actor_id"`
	FromStatus string    `json:"from_status"`
	ToStatus   string    `json:"to_status"`
	Note       string    `json:"note"`
	CreatedAt  time.Time `json:"created_at"`

	Actor  User   `json:"actor,omitempty"`
	Rental Rental `json:"-"`
}

type RentalLogResponse struct {
	ID         uint      `json:"id"`
	RentalID   uint      `json:"rental_id"`
	ActorID    uint      `json:"actor_id"`
	ActorName  string    `json:"actor_name,omitempty"`
	FromStatus string    `json:"from_status"`
	ToStatus   string    `json:"to_status"`
	Note       string    `json:"note"`
	CreatedAt  time.Time `json:"created_at"`
}
