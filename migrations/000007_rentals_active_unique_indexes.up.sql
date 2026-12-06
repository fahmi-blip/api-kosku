CREATE UNIQUE INDEX IF NOT EXISTS idx_rentals_pending_user_room
    ON rentals (user_id, room_id)
    WHERE status = 'pending';

CREATE UNIQUE INDEX IF NOT EXISTS idx_rentals_approved_room
    ON rentals (room_id)
    WHERE status = 'approved';
