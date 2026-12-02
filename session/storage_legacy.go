package session

import (
	"bytes"
	"context"
	"encoding/gob"
	"strings"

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
// good. Delete removes the bare entry too, so destroying or regenerating a
// session cannot bring an older copy back through the fallback.
type legacyPayloadStorage struct {
	fiber.Storage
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
		return payload, nil
	}
	return nil, nil
}

// Delete removes a session, along with its pre-v3.7.0 entry.
func (s *legacyPayloadStorage) Delete(key string) error {
	return s.DeleteWithContext(context.Background(), key)
}

// DeleteWithContext is Delete bounded by ctx.
func (s *legacyPayloadStorage) DeleteWithContext(ctx context.Context, key string) error {
	if err := s.Storage.DeleteWithContext(ctx, key); err != nil {
		return err
	}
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
