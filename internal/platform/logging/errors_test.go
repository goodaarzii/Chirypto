package logging

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestSafeErrorCategoryDoesNotExposeErrorText(t *testing.T) {
	secretError := errors.New("password=do-not-log")
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "nil", want: "none"},
		{name: "unknown failure", err: secretError, want: "failure"},
		{name: "wrapped timeout", err: fmt.Errorf("dependency failed: %w", context.DeadlineExceeded), want: "timeout"},
		{name: "wrapped cancellation", err: fmt.Errorf("dependency failed: %w", context.Canceled), want: "canceled"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := SafeErrorCategory(tt.err); got != tt.want {
				t.Fatalf("SafeErrorCategory() = %q, want %q", got, tt.want)
			}
		})
	}
}
