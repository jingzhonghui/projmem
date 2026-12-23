package projmem

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func safeSessionName(sessionID string) (string, error) {
	id := strings.TrimSpace(sessionID)
	if id == "" {
		return "", errors.New("session id is required")
	}
	var b strings.Builder
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-', r == '.':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := b.String()
	if out == "" || out == "." || out == ".." {
		return "", fmt.Errorf("invalid session id %q", sessionID)
	}
	return out, nil
}

func sessionReviewPath(store *Store, sessionID string) (string, error) {
	name, err := safeSessionName(sessionID)
	if err != nil {
		return "", err
	}
	return filepath.Join(store.SessionsDir(), name+".json"), nil
}

func MarkSessionReviewed(store *Store, sessionID, projectKey, decision, note string) error {
	if store == nil {
		store = NewStore("")
	}
	if err := store.EnsureRoot(); err != nil {
		return err
	}
	path, err := sessionReviewPath(store, sessionID)
	if err != nil {
		return err
	}
	if decision == "" {
		decision = "recorded"
	}
	rec := SessionReview{
		SessionID:  sessionID,
		ProjectKey: projectKey,
		Decision:   decision,
		Note:       strings.TrimSpace(note),
		ReviewedAt: time.Now().UTC(),
	}
	b, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	return atomicWrite(path, append(b, '\n'), 0600)
}

func IsSessionReviewed(store *Store, sessionID string) (bool, *SessionReview, error) {
	if store == nil {
		store = NewStore("")
	}
	path, err := sessionReviewPath(store, sessionID)
	if err != nil {
		return false, nil, err
	}
	b, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil, nil
		}
		return false, nil, err
	}
	var rec SessionReview
	if err := json.Unmarshal(b, &rec); err != nil {
		return false, nil, err
	}
	return true, &rec, nil
}
