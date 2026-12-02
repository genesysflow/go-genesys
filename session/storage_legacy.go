package session

import (
	"bytes"
	"context"
	"encoding/gob"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v3"
)

// sessionKeyPrefix mirrors Fiber's unexported session storageKeyPrefix.
// Since Fiber v3.7.0 the session store keeps a session under
// "session:" + id; earlier releases, Fiber v2 included, used the bare id.
const sessionKeyPrefix = "session:"

// legacyPayloadStorage reads sessions written before the current Fiber
// release, so an upgrade does not sign every user out.
//
// Two things changed upstream:
//
//   - Fiber v2 encoded a session as a gob map[string]any; v3 encodes and
//     expects a gob map[any]any, and gob refuses to decode one into the
//     other. Get re-encodes such a payload in the v3 form.
//   - Fiber v3.7.0 moved sessions from the bare id to "session:" + id. When
//     the prefixed key is missing, Get falls back to the bare id, but only
//     for an entry that decodes as a session, so a storage shared with other
//     middleware never hands their entries to the session store.
//
// The next Save writes the session under the new key in the v3 form for
// good, and then retires the bare entry, so losing the new key later (to
// eviction or a shorter lifetime) cannot bring the old snapshot back.
// Delete removes the bare entry first, so a destroy or regenerate that fails
// halfway leaves the current entry rather than only the older copy.
type legacyPayloadStorage struct {
	fiber.Storage

	// migrating holds the keys Get served from a bare entry, until a Set of
	// that key retires it.
	migrating sync.Map
}

// Get retrieves a session payload, converting a legacy one to the v3 form.
func (s *legacyPayloadStorage) Get(key string) ([]byte, error) {
	return s.GetWithContext(context.Background(), key)
}

// GetWithContext is Get bounded by ctx.
func (s *legacyPayloadStorage) GetWithContext(ctx context.Context, key string) ([]byte, error) {
	raw, err := s.Storage.GetWithContext(ctx, key)
	if err != nil {
		return nil, err
	}
	if raw != nil {
		return upgradeLegacyPayload(raw), nil
	}
	bare, ok := legacyKey(key)
	if !ok {
		return nil, nil
	}
	raw, err = s.Storage.GetWithContext(ctx, bare)
	if err != nil || raw == nil {
		return nil, err
	}
	if payload, ok := sessionPayload(raw); ok {
		s.migrating.Store(key, struct{}{})
		return payload, nil
	}
	return nil, nil
}

// Set stores a session payload, retiring its pre-v3.7.0 entry once the
// session has moved to the new key.
func (s *legacyPayloadStorage) Set(key string, val []byte, exp time.Duration) error {
	return s.SetWithContext(context.Background(), key, val, exp)
}

// SetWithContext is Set bounded by ctx.
func (s *legacyPayloadStorage) SetWithContext(ctx context.Context, key string, val []byte, exp time.Duration) error {
	if err := s.Storage.SetWithContext(ctx, key, val, exp); err != nil {
		return err
	}
	if _, ok := s.migrating.LoadAndDelete(key); ok {
		if err := s.deleteLegacy(ctx, key); err != nil {
			// The session is stored, but the old copy could come back
			// through the fallback: report it, and retry on the next save.
			s.migrating.Store(key, struct{}{})
			return fmt.Errorf("session: retire pre-v3.7.0 entry: %w", err)
		}
	}
	return nil
}

// Delete removes a session, along with its pre-v3.7.0 entry.
func (s *legacyPayloadStorage) Delete(key string) error {
	return s.DeleteWithContext(context.Background(), key)
}

// DeleteWithContext is Delete bounded by ctx. The bare entry goes first:
// were the current one deleted first and the second delete to fail, the
// fallback would load the older copy back.
func (s *legacyPayloadStorage) DeleteWithContext(ctx context.Context, key string) error {
	if err := s.deleteLegacy(ctx, key); err != nil {
		return err
	}
	s.migrating.Delete(key)
	return s.Storage.DeleteWithContext(ctx, key)
}

// deleteLegacy removes the pre-v3.7.0 entry of key when one holds a session.
func (s *legacyPayloadStorage) deleteLegacy(ctx context.Context, key string) error {
	bare, ok := legacyKey(key)
	if !ok {
		return nil
	}
	raw, err := s.Storage.GetWithContext(ctx, bare)
	if err != nil || raw == nil {
		return err
	}
	if _, ok := sessionPayload(raw); !ok {
		return nil // not a session: another middleware's entry
	}
	return s.Storage.DeleteWithContext(ctx, bare)
}

// legacyKey returns the bare id a pre-v3.7.0 release stored the session
// under. A bare id that itself carries the prefix is refused: the cookie
// "session:<id>" would otherwise reach the current entry of session <id>
// and copy it to a key that destroying <id> leaves behind.
func legacyKey(key string) (string, bool) {
	bare, ok := strings.CutPrefix(key, sessionKeyPrefix)
	if !ok || bare == "" || strings.HasPrefix(bare, sessionKeyPrefix) {
		return "", false
	}
	return bare, true
}

// upgradeLegacyPayload returns raw in the v3 encoding when it holds a v2
// payload, and raw itself otherwise.
func upgradeLegacyPayload(raw []byte) []byte {
	if upgraded, ok := upgradeV2Payload(raw); ok {
		return upgraded
	}
	return raw
}

// sessionPayload returns raw in the v3 encoding and true when it holds a
// session written by Fiber v2 or v3, and false for anything else.
func sessionPayload(raw []byte) ([]byte, bool) {
	if upgraded, ok := upgradeV2Payload(raw); ok {
		return upgraded, true
	}
	var current map[any]any
	if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&current); err != nil {
		return nil, false
	}
	return raw, true
}

// upgradeV2Payload re-encodes a Fiber v2 payload (a gob map[string]any) as
// a v3 one (a gob map[any]any). gob checks the wire type before it decodes
// any values, so anything else is told apart without decoding it.
func upgradeV2Payload(raw []byte) ([]byte, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	var legacy map[string]any
	if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&legacy); err != nil {
		return nil, false
	}
	current := make(map[any]any, len(legacy))
	for key, value := range legacy {
		current[key] = value
	}
	var buf bytes.Buffer
	if err := gob.NewEncoder(&buf).Encode(&current); err != nil {
		return nil, false
	}
	return buf.Bytes(), true
}
