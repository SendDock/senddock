package service

import (
	"context"
	"errors"
)

var ErrQuotaExceeded = errors.New("plan limit exceeded")

type QuotaGate interface {
	AllowSubscribers(ctx context.Context, projectID string, adding int) error
	AllowProject(ctx context.Context, workspaceID string) error
	AllowMember(ctx context.Context, workspaceID string) error
	AllowWorkspace(ctx context.Context, userID string) error
}
