package api

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"

	"golang.org/x/crypto/bcrypt"

	"github.com/guusli/visst/server/internal/store"
)

// These run from the command line on the server, where nobody is signed in:
// registration is closed, and the server sends no email.

// CreateUser makes a user in a new household of their own, the first one as
// super admin, and returns their password.
func (s *Server) CreateUser(ctx context.Context, email string) (string, error) {
	password, err := generatedPassword()
	if err != nil {
		return "", err
	}
	return password, s.inTx(ctx, func(q *store.Queries) error {
		if err := q.LockFirstUser(ctx); err != nil {
			return fmt.Errorf("lock first user: %w", err)
		}
		exists, err := q.AnyUserExists(ctx)
		if err != nil {
			return fmt.Errorf("look for users: %w", err)
		}
		role := "super_admin"
		if exists {
			role = "admin"
		}
		familyID, err := q.InsertFamily(ctx, store.InsertFamilyParams{Name: new("Household"), Now: pgTimestamp(railsNow())})
		if err != nil {
			return fmt.Errorf("insert family: %w", err)
		}
		if _, err := s.insertUser(ctx, q, newUser{familyID: familyID, email: normalizeEmail(email), role: role, password: password}); err != nil {
			return err
		}
		return createCategories(ctx, q, familyID)
	})
}

func createCategories(ctx context.Context, q *store.Queries, familyID string) error {
	current := &Current{Family: store.GetFamilyRow{ID: familyID}}
	for _, category := range defaultCategories {
		if err := findOrCreateCategory(ctx, q, current, category); err != nil {
			return err
		}
	}
	return nil
}

// ResetPassword gives the user a new password, which it returns, and signs
// them out everywhere.
func (s *Server) ResetPassword(ctx context.Context, email string) (string, error) {
	user, found, err := s.findUserByEmail(ctx, normalizeEmail(email))
	if err != nil {
		return "", err
	}
	if !found {
		return "", errors.New("no user has that email")
	}
	password, err := generatedPassword()
	if err != nil {
		return "", err
	}
	digest, err := bcrypt.GenerateFromPassword([]byte(password), bcryptCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	return password, s.inTx(ctx, func(q *store.Queries) error {
		now := pgTimestamp(railsNow())
		if err := q.UpdateUserPassword(ctx, store.UpdateUserPasswordParams{ID: user.ID, PasswordDigest: new(string(digest)), UpdatedAt: now}); err != nil {
			return fmt.Errorf("update password: %w", err)
		}
		log := store.InsertSecurityAuditLogParams{UserID: &user.ID, EventType: "password_changed", Now: now}
		if err := q.InsertSecurityAuditLog(ctx, log); err != nil {
			return fmt.Errorf("insert security audit log: %w", err)
		}
		deleted, err := q.EndUserSessions(ctx, user.ID)
		if err != nil {
			return fmt.Errorf("delete sessions: %w", err)
		}
		return decrementSessionsCount(ctx, q, user.ID, deleted)
	})
}

// generatedPassword is random and meets the password rules.
func generatedPassword() (string, error) {
	password := rand.Text() + "-aA1!"
	if messages := newPasswordErrors(password); len(messages) > 0 {
		return "", fmt.Errorf("generated password: %s", toSentence(messages))
	}
	return password, nil
}
