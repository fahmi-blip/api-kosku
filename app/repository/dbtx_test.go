package repository

import (
	"errors"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestPgErrorHelpers(t *testing.T) {
	deadlockErr := fmt.Errorf("wrap: %w", &pgconn.PgError{Code: codeDeadlockDetected})
	serErr := &pgconn.PgError{Code: codeSerializationFailure}
	uniqueErr := &pgconn.PgError{Code: codeUniqueViolation, ConstraintName: "idx_rentals_approved_room"}
	otherErr := errors.New("plain error")

	if !isRetryable(deadlockErr) {
		t.Fatal("expected deadlock error (40P01) to be retryable")
	}
	if !isRetryable(serErr) {
		t.Fatal("expected serialization failure (40001) to be retryable")
	}
	if isRetryable(uniqueErr) || isRetryable(otherErr) {
		t.Fatal("expected non-transient errors not to be retryable")
	}
	if !isUniqueConstraint(uniqueErr, "idx_rentals_approved_room") {
		t.Fatal("expected matching unique constraint to return true")
	}
	if isUniqueConstraint(uniqueErr, "other_constraint") {
		t.Fatal("expected non-matching unique constraint to return false")
	}
}
