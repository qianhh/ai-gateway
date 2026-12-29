package auth

import (
	"context"
	"encoding/json"
	"time"

	"github.com/redis/go-redis/v9"
)

const oidcRedisKeyPrefix = "ai-gateway:oidc:"

var consumeRedisValue = redis.NewScript(`local value = redis.call("GET", KEYS[1]); if value then redis.call("DEL", KEYS[1]); end; return value`)

// redisOIDCStateStore stores OIDC transactions and administrator sessions in Redis.
type redisOIDCStateStore struct {
	// client executes Redis commands for OIDC state.
	client *redis.Client
}

// SaveTransaction stores a login transaction until its authorization window expires.
func (s *redisOIDCStateStore) SaveTransaction(ctx context.Context, state string, transaction loginTransaction, ttl time.Duration) error {
	return s.save(ctx, "transaction:"+state, transaction, ttl)
}

// ConsumeTransaction atomically returns and removes a pending login transaction.
func (s *redisOIDCStateStore) ConsumeTransaction(ctx context.Context, state string) (loginTransaction, bool, error) {
	text, err := consumeRedisValue.Run(ctx, s.client, []string{oidcRedisKeyPrefix + "transaction:" + state}).Text()
	if err == redis.Nil {
		return loginTransaction{}, false, nil
	}
	if err != nil {
		return loginTransaction{}, false, err
	}
	var transaction loginTransaction
	if err := json.Unmarshal([]byte(text), &transaction); err != nil {
		return loginTransaction{}, false, err
	}
	return transaction, true, nil
}

// SaveSession stores a verified administrator principal until the ID token expires.
func (s *redisOIDCStateStore) SaveSession(ctx context.Context, sessionID string, session adminSession, ttl time.Duration) error {
	return s.save(ctx, "session:"+sessionID, session, ttl)
}

// GetSession returns a verified administrator session when it is still present.
func (s *redisOIDCStateStore) GetSession(ctx context.Context, sessionID string) (adminSession, bool, error) {
	value, err := s.client.Get(ctx, oidcRedisKeyPrefix+"session:"+sessionID).Bytes()
	if err == redis.Nil {
		return adminSession{}, false, nil
	}
	if err != nil {
		return adminSession{}, false, err
	}
	var session adminSession
	if err := json.Unmarshal(value, &session); err != nil {
		return adminSession{}, false, err
	}
	return session, true, nil
}

// DeleteSession revokes a server-side administrator session.
func (s *redisOIDCStateStore) DeleteSession(ctx context.Context, sessionID string) error {
	return s.client.Del(ctx, oidcRedisKeyPrefix+"session:"+sessionID).Err()
}

func (s *redisOIDCStateStore) save(ctx context.Context, suffix string, value any, ttl time.Duration) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return s.client.Set(ctx, oidcRedisKeyPrefix+suffix, encoded, ttl).Err()
}
