package rediscache

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

const maxBrowserCSRFTokenTTL = 24 * time.Hour
const maxBrowserCSRFTokenHashes = 8

func (c *Client) StoreBrowserCSRFToken(ctx context.Context, refreshDigest, token string, ttl time.Duration) error {
	if c == nil || c.client == nil || ctx == nil || !validBrowserTicketDigest(refreshDigest) ||
		!validBrowserCSRFToken(token) || ttl < time.Millisecond || ttl > maxBrowserCSRFTokenTTL {
		return errors.New("invalid browser CSRF token write")
	}
	csrfDigest := sha256.Sum256([]byte(token))
	key := browserCSRFKey(refreshDigest)
	entry := strconv.FormatInt(time.Now().Add(ttl).Unix(), 10) + ":" + hex.EncodeToString(csrfDigest[:])
	pipe := c.client.TxPipeline()
	pipe.LPush(ctx, key, entry)
	pipe.LTrim(ctx, key, 0, maxBrowserCSRFTokenHashes-1)
	pipe.Expire(ctx, key, ttl)
	if _, err := pipe.Exec(ctx); err != nil {
		return errors.New("Redis browser CSRF token write failed")
	}
	return nil
}

func (c *Client) ValidateBrowserCSRFToken(ctx context.Context, refreshDigest, token string) (bool, error) {
	if c == nil || c.client == nil || ctx == nil || !validBrowserTicketDigest(refreshDigest) || !validBrowserCSRFToken(token) {
		return false, errors.New("invalid browser CSRF token read")
	}
	stored, err := c.client.LRange(ctx, browserCSRFKey(refreshDigest), 0, maxBrowserCSRFTokenHashes-1).Result()
	if err != nil {
		if errors.Is(err, redis.Nil) {
			return false, nil
		}
		return false, errors.New("Redis browser CSRF token read failed")
	}
	want := sha256.Sum256([]byte(token))
	valid := false
	for _, candidate := range stored {
		expiresAt, digest, ok := strings.Cut(candidate, ":")
		if !ok {
			continue
		}
		expiresAtUnix, err := strconv.ParseInt(expiresAt, 10, 64)
		if err != nil || time.Now().Unix() >= expiresAtUnix {
			continue
		}
		valid = subtleCompareHex(digest, want[:]) || valid
	}
	return valid, nil
}

func (c *Client) DeleteBrowserCSRFToken(ctx context.Context, refreshDigest string) error {
	if c == nil || c.client == nil || ctx == nil || !validBrowserTicketDigest(refreshDigest) {
		return errors.New("invalid browser CSRF token delete")
	}
	if err := c.client.Del(ctx, browserCSRFKey(refreshDigest)).Err(); err != nil {
		return errors.New("Redis browser CSRF token delete failed")
	}
	return nil
}

func validBrowserCSRFToken(token string) bool {
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	return err == nil && len(decoded) == 32 && base64.RawURLEncoding.EncodeToString(decoded) == token
}

func subtleCompareHex(stored string, expected []byte) bool {
	decoded, err := hex.DecodeString(stored)
	if err != nil || len(decoded) != len(expected) {
		return false
	}
	return subtle.ConstantTimeCompare(decoded, expected) == 1
}

func browserCSRFKey(refreshDigest string) string {
	return "auth:browser-csrf:v1:" + refreshDigest
}
