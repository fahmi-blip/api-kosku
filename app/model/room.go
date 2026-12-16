package model

import "time"

const (
	RoomAvailable   = "available"
	RoomOccupied    = "occupied"
	RoomMaintenance = "maintenance"
)

type Room struct {
	ID            uint      `json:"id"`
	Code          string    `json:"code"`
	Name          string    `json:"name"`
	PricePerMonth float64   `json:"price_per_month"`
	Facilities    string    `json:"facilities"`
	Status        string    `json:"status"`
	Version       int       `json:"version"`
	CreatedAt     time.Time `json:"created_at"`
	Rentals       []Rental  `json:"rentals,omitempty"`
}

type RoomRequest struct {
	Code          string  `json:"code"`
	Name          string  `json:"name"`
	PricePerMonth float64 `json:"price_per_month"`
	Facilities    string  `json:"facilities"`
	Status        string  `json:"status"`
	Version       int     `json:"version"`
}

type RoomResponse struct {
	ID            uint      `json:"id"`
	Code          string    `json:"code"`
	Name          string    `json:"name"`
	PricePerMonth float64   `json:"price_per_month"`
	Facilities    string    `json:"facilities"`
	Status        string    `json:"status"`
	Version       int       `json:"version"`
	CreatedAt     time.Time `json:"created_at"`
}
