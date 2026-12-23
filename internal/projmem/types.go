package projmem

import (
	"errors"
	"time"
)

const (
	CategoryBusiness   = "business"
	CategoryConstraint = "constraint"
	CategoryPitfall    = "pitfall"
	CategoryConvention = "convention"
	CategoryDecision   = "decision"
	CategoryReference  = "reference"

	StatusActive     = "active"
	StatusSuperseded = "superseded"
	StatusRetired    = "retired"

	OriginManual   = "manual"
	OriginLive     = "live"
	OriginBackfill = "backfill"
)

var Categories = []string{
	CategoryBusiness,
	CategoryConstraint,
	CategoryPitfall,
	CategoryConvention,
	CategoryDecision,
	CategoryReference,
}

func ValidCategory(c string) bool {
	for _, x := range Categories {
		if x == c {
			return true
		}
	}
	return false
}

var (
	ErrNotFound  = errors.New("not found")
	ErrDuplicate = errors.New("duplicate active memory")
)

type Project struct {
	Key          string    `json:"key"`
	CanonicalURL string    `json:"canonical_url"`
	Aliases      []string  `json:"aliases"`
	Name         string    `json:"name"`
	Fallback     bool      `json:"fallback,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

type Provenance struct {
	Source    string    `json:"source,omitempty"`
	SessionID string    `json:"session_id,omitempty"`
	At        time.Time `json:"at,omitempty"`
}

type Entry struct {
	ID               string       `json:"id"`
	Category         string       `json:"category"`
	Text             string       `json:"text"`
	Tags             []string     `json:"tags,omitempty"`
	Origin           string       `json:"origin,omitempty"`
	Source           string       `json:"source,omitempty"`
	Status           string       `json:"status"`
	CreatedAt        time.Time    `json:"created_at"`
	UpdatedAt        time.Time    `json:"updated_at"`
	Supersedes       string       `json:"supersedes,omitempty"`
	SupersededBy     string       `json:"superseded_by,omitempty"`
	SupersededReason string       `json:"superseded_reason,omitempty"`
	RetiredReason    string       `json:"retired_reason,omitempty"`
	Provenance       []Provenance `json:"provenance,omitempty"`
}

type EntriesFile struct {
	Version int     `json:"version"`
	Entries []Entry `json:"entries"`
}

type SessionReview struct {
	SessionID  string    `json:"session_id"`
	ProjectKey string    `json:"project_key,omitempty"`
	Decision   string    `json:"decision"`
	Note       string    `json:"note,omitempty"`
	ReviewedAt time.Time `json:"reviewed_at"`
}

type RepoIdentity struct {
	Root         string
	CanonicalURL string
	Aliases      []string
	Fallback     bool
	Name         string
}

type AddOptions struct {
	Category   string
	Text       string
	Tags       []string
	Origin     string
	Source     string
	Provenance []Provenance
	Now        time.Time
}

type UpdateOptions struct {
	ID         string
	Text       *string
	Category   *string
	Tags       []string
	TagsSet    bool
	Origin     string
	Source     string
	Reason     string
	Provenance []Provenance
	Now        time.Time
}

type DeleteOptions struct {
	ID     string
	Reason string
	Now    time.Time
}

type ListOptions struct {
	IncludeInactive bool
	Category        string
}

type SearchOptions struct {
	Query           string
	Category        string
	IncludeInactive bool
	Limit           int
}
