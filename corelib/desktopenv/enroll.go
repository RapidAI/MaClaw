package desktopenv

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"sync"
	"time"
)

var (
	ErrCodeInvalid  = errors.New("enrollment code is invalid")
	ErrCodeExpired  = errors.New("enrollment code has expired")
	ErrCodeUsed     = errors.New("enrollment code has already been used")
	ErrCodeAccount  = errors.New("enrollment code is bound to another account")
	ErrCodeRequired = errors.New("enrollment code is required")
)

// Code is a one-time registration code bound to one MaClaw account.
// It lasts CodeTTL and is spent on the first enroll attempt, including a
// failed attempt. A second use, another account, or an expired code is refused.
type Code struct {
	Code    string
	Account string
	// IssuedBy is the account that asked for the code. It rides along so the
	// machine that registered a computer for somebody else keeps the right to
	// remove that computer again.
	IssuedBy string
	Until    time.Time
	Spent    bool
}

// CodeBook issues and spends account-bound codes. Hub keeps the book;
// the GUI never stores an unused code after a successful enroll.
type CodeBook struct {
	mu    sync.Mutex
	now   func() time.Time
	codes map[string]Code
}

func NewCodeBook() *CodeBook {
	return &CodeBook{now: time.Now, codes: map[string]Code{}}
}

func (b *CodeBook) SetNow(now func() time.Time) {
	if b == nil || now == nil {
		return
	}
	b.mu.Lock()
	b.now = now
	b.mu.Unlock()
}

// Issue returns a 16-hex code bound to account. The plain code is returned
// once. The book stores only the hash.
func (b *CodeBook) Issue(account string) (Code, error) {
	return b.IssueBy(account, account)
}

// IssueBy returns a code bound to account and records who asked for it. The
// two differ when one account registers a computer for another account: the
// code stays bound to the owner, and the requester keeps the trail.
func (b *CodeBook) IssueBy(account, issuedBy string) (Code, error) {
	if b == nil {
		return Code{}, ErrCodeInvalid
	}
	account = strings.TrimSpace(account)
	if account == "" {
		return Code{}, ErrInvalidAccount
	}
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return Code{}, err
	}
	plain := strings.ToUpper(hex.EncodeToString(buf[:]))
	b.mu.Lock()
	issued := Code{
		Code:     plain,
		Account:  account,
		IssuedBy: strings.TrimSpace(issuedBy),
		Until:    b.now().Add(CodeTTL),
	}
	stored := issued
	stored.Code = ""
	b.sweepLocked()
	b.codes[hashCode(plain)] = stored
	b.mu.Unlock()
	return issued, nil
}

// Spend checks account binding, expiry, and one-time use. The code is spent
// even when the later enroll write fails, matching the private bot rule:
// do not retry an expired or used code.
func (b *CodeBook) Spend(plain, account string) (Code, error) {
	if b == nil {
		return Code{}, ErrCodeInvalid
	}
	plain = normalizeCode(plain)
	account = strings.TrimSpace(account)
	if plain == "" {
		return Code{}, ErrCodeRequired
	}
	if account == "" {
		return Code{}, ErrInvalidAccount
	}
	if !validCodeShape(plain) {
		return Code{}, ErrCodeInvalid
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	item, ok := b.codes[hashCode(plain)]
	if !ok {
		return Code{}, ErrCodeInvalid
	}
	if item.Spent {
		return Code{}, ErrCodeUsed
	}
	if !b.now().Before(item.Until) {
		delete(b.codes, hashCode(plain))
		return Code{}, ErrCodeExpired
	}
	// Any attempt spends the code, including a wrong account. A stolen code
	// must not be retried against other accounts.
	item.Spent = true
	item.Code = ""
	b.codes[hashCode(plain)] = item
	if !strings.EqualFold(item.Account, account) {
		return Code{}, ErrCodeAccount
	}
	item.Account = account
	return item, nil
}

func (b *CodeBook) sweepLocked() {
	now := b.now()
	for key, item := range b.codes {
		if item.Spent || !now.Before(item.Until) {
			delete(b.codes, key)
		}
	}
}

func normalizeCode(code string) string {
	return strings.ToUpper(strings.TrimSpace(code))
}

func validCodeShape(code string) bool {
	if len(code) != 16 {
		return false
	}
	for _, r := range code {
		switch {
		case r >= '0' && r <= '9', r >= 'A' && r <= 'F':
		default:
			return false
		}
	}
	return true
}

func hashCode(plain string) string {
	sum := sha256.Sum256([]byte(normalizeCode(plain)))
	return hex.EncodeToString(sum[:])
}
