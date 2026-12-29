package service

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/senddock/senddock/internal/db"
)

const (
	ScopeSend              = "send"
	ScopeBroadcast         = "broadcast"
	ScopeSubscribersRead   = "subscribers:read"
	ScopeSubscribersWrite  = "subscribers:write"
	ScopeStatsRead         = "stats:read"
	ScopeTemplatesRead     = "templates:read"
	ScopeTemplatesWrite    = "templates:write"
	ScopeSegmentsRead      = "segments:read"
	ScopeSegmentsWrite     = "segments:write"
	ScopeWebhooksRead      = "webhooks:read"
	ScopeWebhooksWrite     = "webhooks:write"
	ScopeCampaignsRead     = "campaigns:read"
	ScopeCampaignsWrite    = "campaigns:write"
	ScopeSuppressionsRead  = "suppressions:read"
	ScopeSuppressionsWrite = "suppressions:write"
)

var AllAPIKeyScopes = []string{
	ScopeSend,
	ScopeBroadcast,
	ScopeSubscribersRead,
	ScopeSubscribersWrite,
	ScopeStatsRead,
	ScopeTemplatesRead,
	ScopeTemplatesWrite,
	ScopeSegmentsRead,
	ScopeSegmentsWrite,
	ScopeWebhooksRead,
	ScopeWebhooksWrite,
	ScopeCampaignsRead,
	ScopeCampaignsWrite,
	ScopeSuppressionsRead,
	ScopeSuppressionsWrite,
}

var DefaultAPIKeyScopes = []string{
	ScopeSend,
	ScopeBroadcast,
	ScopeSubscribersWrite,
	ScopeStatsRead,
}

var validAPIKeyScopes = func() map[string]bool {
	m := make(map[string]bool, len(AllAPIKeyScopes))
	for _, s := range AllAPIKeyScopes {
		m[s] = true
	}
	return m
}()

var ErrInvalidAPIKeyScopes = errors.New("invalid api key scopes")

func NormalizeAPIKeyScopes(scopes []string) ([]string, error) {
	if len(scopes) == 0 {
		out := make([]string, len(DefaultAPIKeyScopes))
		copy(out, DefaultAPIKeyScopes)
		return out, nil
	}
	seen := make(map[string]bool, len(scopes))
	out := make([]string, 0, len(scopes))
	for _, raw := range scopes {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if !validAPIKeyScopes[s] {
			return nil, fmt.Errorf("%w: unknown scope %q", ErrInvalidAPIKeyScopes, s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: at least one scope is required", ErrInvalidAPIKeyScopes)
	}
	return out, nil
}

type APIKeyService struct {
	queries *db.Queries
}

func NewAPIKeyService(queries *db.Queries) *APIKeyService {
	return &APIKeyService{queries: queries}
}

type APIKeyCreateResult struct {
	Key    string    `json:"key"`
	APIKey db.ApiKey `json:"api_key"`
}

func (s *APIKeyService) Create(ctx context.Context, projectID, name string, scopes ...string) (APIKeyCreateResult, error) {
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return APIKeyCreateResult{}, errors.New("invalid project id")
	}

	normalized, err := NormalizeAPIKeyScopes(scopes)
	if err != nil {
		return APIKeyCreateResult{}, err
	}

	rawBytes := make([]byte, 32)
	if _, err := rand.Read(rawBytes); err != nil {
		return APIKeyCreateResult{}, err
	}
	rawKey := "sk_" + hex.EncodeToString(rawBytes)
	prefix := rawKey[:10]

	hash := sha256.Sum256([]byte(rawKey))
	keyHash := hex.EncodeToString(hash[:])

	apiKey, err := s.queries.CreateAPIKey(ctx, db.CreateAPIKeyParams{
		ProjectID: pid,
		Name:      name,
		KeyHash:   keyHash,
		KeyPrefix: prefix,
		Scopes:    normalized,
	})
	if err != nil {
		return APIKeyCreateResult{}, err
	}

	return APIKeyCreateResult{
		Key:    rawKey,
		APIKey: apiKey,
	}, nil
}

func (s *APIKeyService) UpdateScopes(ctx context.Context, keyID, projectID string, scopes []string) (db.ApiKey, error) {
	kid, err := uuid.Parse(keyID)
	if err != nil {
		return db.ApiKey{}, errors.New("invalid key id")
	}
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return db.ApiKey{}, errors.New("invalid project id")
	}
	if len(scopes) == 0 {
		return db.ApiKey{}, fmt.Errorf("%w: at least one scope is required", ErrInvalidAPIKeyScopes)
	}
	normalized, err := NormalizeAPIKeyScopes(scopes)
	if err != nil {
		return db.ApiKey{}, err
	}
	return s.queries.UpdateAPIKeyScopes(ctx, db.UpdateAPIKeyScopesParams{
		Scopes:    normalized,
		ID:        kid,
		ProjectID: pid,
	})
}

func (s *APIKeyService) ListByProject(ctx context.Context, projectID string) ([]db.ApiKey, error) {
	pid, err := uuid.Parse(projectID)
	if err != nil {
		return nil, errors.New("invalid project id")
	}

	return s.queries.ListAPIKeysByProject(ctx, pid)
}

func (s *APIKeyService) Delete(ctx context.Context, keyID, projectID string) error {
	kid, err := uuid.Parse(keyID)
	if err != nil {
		return errors.New("invalid key id")
	}

	pid, err := uuid.Parse(projectID)
	if err != nil {
		return errors.New("invalid project id")
	}

	return s.queries.DeleteAPIKey(ctx, db.DeleteAPIKeyParams{
		ID:        kid,
		ProjectID: pid,
	})
}

func (s *APIKeyService) ValidateKey(ctx context.Context, rawKey string) (db.ApiKey, error) {
	hash := sha256.Sum256([]byte(rawKey))
	keyHash := hex.EncodeToString(hash[:])

	apiKey, err := s.queries.GetAPIKeyByHash(ctx, keyHash)
	if err != nil {
		return db.ApiKey{}, errors.New("invalid api key")
	}

	s.queries.UpdateAPIKeyLastUsed(ctx, apiKey.ID)

	return apiKey, nil
}
