package auth

import (
	"sync"
	"time"
)

// RefreshStore tracks one-time refresh tokens and user-level revocation.
//
// The default MemoryRefreshStore is process-local: it does not survive restarts
// and does not coordinate across replicas. Production multi-instance apps should
// implement this with Redis or a database.
type RefreshStore interface {
	// Put stores refresh token id (JWT jti) for userID until expiresAt.
	Put(id, userID string, expiresAt time.Time) error
	// Consume atomically loads and deletes id. ok is false if missing, expired, or revoked.
	Consume(id string) (userID string, ok bool)
	// RevokeUser invalidates outstanding refresh tokens for userID until their TTL would have elapsed.
	RevokeUser(userID string)
	// Revoked reports whether userID is currently revoked.
	Revoked(userID string) bool
}

// ScopedRevoker is an optional RefreshStore extension. A store whose
// ScopedRevocation reports true promises that Consume already rejects every
// token issued before the user's last RevokeUser call. Authenticator.Refresh
// then skips the Revoked check, so a revoked user who signs in again gets a
// working refresh token right away instead of being locked out until the
// revocation window ends. MemoryRefreshStore implements it.
type ScopedRevoker interface {
	ScopedRevocation() bool
}

type memoryRefresh struct {
	UserID    string
	Seq       uint64 // store-wide order of Put and RevokeUser calls
	ExpiresAt time.Time
}

type memoryRevocation struct {
	At  time.Time
	Seq uint64
}

// MemoryRefreshStore is an in-process RefreshStore with TTL and lazy GC.
type MemoryRefreshStore struct {
	mu        sync.Mutex
	ttl       time.Duration
	tokens    map[string]memoryRefresh
	revokedAt map[string]memoryRevocation // last RevokeUser call; kept for ttl
	seq       uint64
	lastGC    time.Time
}

// NewMemoryRefreshStore returns a process-local store. ttl is used for
// revocation expiry (default 7d) and GC cadence.
func NewMemoryRefreshStore(ttl time.Duration) *MemoryRefreshStore {
	if ttl <= 0 {
		ttl = 7 * 24 * time.Hour
	}
	return &MemoryRefreshStore{
		ttl:       ttl,
		tokens:    make(map[string]memoryRefresh),
		revokedAt: make(map[string]memoryRevocation),
	}
}

// Put implements RefreshStore.
func (s *MemoryRefreshStore) Put(id, userID string, expiresAt time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gcLocked(time.Now())
	s.seq++
	s.tokens[id] = memoryRefresh{UserID: userID, Seq: s.seq, ExpiresAt: expiresAt}
	return nil
}

// Consume implements RefreshStore.
func (s *MemoryRefreshStore) Consume(id string) (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.gcLocked(now)
	rec, ok := s.tokens[id]
	if !ok {
		return "", false
	}
	delete(s.tokens, id)
	if now.After(rec.ExpiresAt) {
		return "", false
	}
	// Only tokens issued before the revocation are invalid; a token from a
	// later login is not.
	if rv, revoked := s.revokedAt[rec.UserID]; revoked && rec.Seq < rv.Seq {
		return "", false
	}
	return rec.UserID, true
}

// RevokeUser implements RefreshStore.
func (s *MemoryRefreshStore) RevokeUser(userID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.gcLocked(now)
	s.seq++
	s.revokedAt[userID] = memoryRevocation{At: now, Seq: s.seq}
	for id, rec := range s.tokens {
		if rec.UserID == userID {
			delete(s.tokens, id)
		}
	}
}

// Revoked implements RefreshStore. It reports whether RevokeUser was called
// for userID within the store's ttl. Tokens issued after that call are still
// valid; see ScopedRevocation.
func (s *MemoryRefreshStore) Revoked(userID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.gcLocked(now)
	rv, ok := s.revokedAt[userID]
	return ok && now.Before(rv.At.Add(s.ttl))
}

// ScopedRevocation implements ScopedRevoker: Consume rejects only tokens
// issued before the user's last RevokeUser call.
func (s *MemoryRefreshStore) ScopedRevocation() bool { return true }

func (s *MemoryRefreshStore) gcLocked(now time.Time) {
	if !s.lastGC.IsZero() && now.Sub(s.lastGC) < time.Minute && len(s.tokens) < 1024 {
		return
	}
	s.lastGC = now
	for id, rec := range s.tokens {
		if now.After(rec.ExpiresAt) {
			delete(s.tokens, id)
		}
	}
	for uid, rv := range s.revokedAt {
		if !now.Before(rv.At.Add(s.ttl)) {
			delete(s.revokedAt, uid)
		}
	}
}
