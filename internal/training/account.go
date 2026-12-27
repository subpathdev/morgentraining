package training

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// ErrForbidden means the signed-in person may not do this.
var ErrForbidden = errors.New("not allowed")

// Account is who signed in: the subject (`sub`) the identity provider gives a
// user. It never changes for a user, unlike a user name. The zero value is no
// account.
type Account struct{ s string }

// ParseAccount accepts a subject of 1 to 255 printable characters without spaces.
func ParseAccount(s string) (Account, error) {
	if s == "" || len(s) > 255 || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || !unicode.IsPrint(r) }) {
		return Account{}, invalid("account: not a subject")
	}
	return Account{s}, nil
}

func (a Account) String() string { return a.s }

// IsZero reports whether a is no account.
func (a Account) IsZero() bool { return a.s == "" }

// AccountStore is the storage of which account is which person.
type AccountStore interface {
	// PersonByAccount returns ErrNotFound if no person has the account.
	PersonByAccount(ctx context.Context, a Account) (Person, error)
	// AccountOf returns the person's account, the zero value if they have none.
	AccountOf(ctx context.Context, personKey string) (Account, error)
	// HasPeopleWithoutAccount reports whether somebody is not linked yet.
	HasPeopleWithoutAccount(ctx context.Context) (bool, error)
	LinkAccount(ctx context.Context, personKey string, a Account) error
}

// PersonFor returns the person of an account, or ErrNotFound.
func (s *Service) PersonFor(ctx context.Context, a Account) (Person, error) {
	if a.IsZero() {
		return Person{}, invalid("account is required")
	}
	return s.repo.PersonByAccount(ctx, a)
}

// Link says that an existing person is this account. Linking the same pair again
// does nothing. A person who already has another account, or an account that
// already is another person, is refused: nothing is ever reassigned silently.
func (s *Service) Link(ctx context.Context, personKey string, a Account) error {
	if a.IsZero() {
		return invalid("account is required")
	}
	return s.repo.Atomic(ctx, func(r Repository) error {
		if _, err := r.Person(ctx, personKey); err != nil {
			return err
		}
		have, err := r.AccountOf(ctx, personKey)
		switch {
		case err != nil:
			return err
		case have == a:
			return nil
		case !have.IsZero():
			return invalid(fmt.Sprintf("person %s is already linked to another account", personKey))
		}
		other, err := r.PersonByAccount(ctx, a)
		switch {
		case err == nil:
			return invalid(fmt.Sprintf("the account is already the person %s", other.Key))
		case !errors.Is(err, ErrNotFound):
			return err
		}
		return r.LinkAccount(ctx, personKey, a)
	})
}

// SignIn returns the person of an account and creates one for a new account,
// named name, following the plan if there is exactly one. While somebody has no
// account yet it creates nobody: the new account could be that person, whose
// history must not be left behind. It returns ErrForbidden then.
func (s *Service) SignIn(ctx context.Context, a Account, name string) (Person, error) {
	if a.IsZero() {
		return Person{}, invalid("account is required")
	}
	today := s.Today()
	var out Person
	err := s.repo.Atomic(ctx, func(r Repository) error {
		p, err := r.PersonByAccount(ctx, a)
		if err == nil {
			out = p
			return nil
		}
		if !errors.Is(err, ErrNotFound) {
			return err
		}
		unlinked, err := r.HasPeopleWithoutAccount(ctx)
		if err != nil {
			return err
		}
		if unlinked {
			return fmt.Errorf("this account is not linked to a person yet: %w", ErrForbidden)
		}
		sum := sha256.Sum256([]byte(a.s))
		out = Person{Key: "p-" + hex.EncodeToString(sum[:6]), Name: strings.TrimSpace(name), Language: "de"}
		if out.Name == "" {
			out.Name = out.Key
		}
		plans, err := r.CurrentVersions(ctx)
		if err != nil {
			return err
		}
		imp := PersonImport{Person: out}
		if len(plans) == 1 {
			imp.Plan = plans[0].PlanKey
		}
		if err := invalid(imp.Person.problems()...); err != nil {
			return err
		}
		if err := savePerson(ctx, r, imp, today); err != nil {
			return err
		}
		return r.LinkAccount(ctx, out.Key, a)
	})
	if err != nil {
		return Person{}, err
	}
	return out, nil
}
