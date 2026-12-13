package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/ghoti-cat/owl/internal/cryptoutil"
	"github.com/google/uuid"
)

const (
	bootstrapPasswordLen      = 20
	bootstrapPasswordAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789"
)

func generateBootstrapPassword() string {
	buf := cryptoutil.RandomBytes(bootstrapPasswordLen)
	out := make([]byte, bootstrapPasswordLen)
	for i, b := range buf {
		out[i] = bootstrapPasswordAlphabet[int(b)%len(bootstrapPasswordAlphabet)]
	}
	return string(out)
}

func isActiveLocalAdmin(u User) bool {
	return u.AuthProvider == ProviderLocal && u.Role == RoleAdmin && !u.Disabled
}

func countActiveLocalAdmins(ctx context.Context, q querier) (int, error) {
	var n int
	err := q.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM users WHERE auth_provider = ? AND role = ? AND disabled = 0`,
		ProviderLocal, RoleAdmin,
	).Scan(&n)
	return n, err
}

func applyIsLastAdmin(u *User, activeLocalAdmins int) {
	u.IsLastAdmin = isActiveLocalAdmin(*u) && activeLocalAdmins <= 1
}

const userSelectCols = `id, username, display_name, email, role, auth_provider, oauth_subject, password_hash, disabled, last_login_at, created_at, updated_at`

func scanUser(row interface{ Scan(...any) error }) (User, error) {
	var u User
	var disabled int
	var lastLogin sql.NullInt64
	var created, updated int64
	if err := row.Scan(
		&u.ID, &u.Username, &u.DisplayName, &u.Email, &u.Role,
		&u.AuthProvider, &u.OAuthSubject, &u.PasswordHash,
		&disabled, &lastLogin, &created, &updated,
	); err != nil {
		return User{}, err
	}
	u.Disabled = disabled != 0
	u.LastLoginAt = fromNullNanos(lastLogin)
	u.CreatedAt = fromNanos(created)
	u.UpdatedAt = fromNanos(updated)
	return u, nil
}

// EnsureBootstrapAdmin guarantees at least one active local admin exists.
// If an active local admin already exists, it returns that user and an empty
// generated password. Otherwise it creates (or reactivates) username with
// rawPassword; when rawPassword is empty, a 20-character random password is
// generated and returned for one-time logging.
func (s *Store) EnsureBootstrapAdmin(ctx context.Context, username, rawPassword string, hashFn func(string) (string, error)) (User, string, error) {
	username = strings.TrimSpace(username)
	if username == "" {
		username = "admin"
	}
	if hashFn == nil {
		return User{}, "", fmt.Errorf("%w: password hash function is required", ErrInvalid)
	}

	var result User
	var generated string
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		existing, ok, err := findActiveLocalAdmin(ctx, tx)
		if err != nil {
			return err
		}
		if ok {
			result = existing
			return nil
		}

		pw := rawPassword
		if pw == "" {
			pw = generateBootstrapPassword()
			generated = pw
		}
		pwHash, err := hashFn(pw)
		if err != nil {
			return fmt.Errorf("hash bootstrap admin password: %w", err)
		}
		result, err = s.provisionBootstrapAdminTx(ctx, tx, username, pwHash)
		return err
	})
	if err != nil {
		return User{}, "", err
	}
	return result, generated, nil
}

func findActiveLocalAdmin(ctx context.Context, q querier) (User, bool, error) {
	existing, err := scanUser(q.QueryRowContext(ctx,
		`SELECT `+userSelectCols+` FROM users WHERE auth_provider = ? AND role = ? AND disabled = 0 ORDER BY created_at ASC LIMIT 1`,
		ProviderLocal, RoleAdmin,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, false, nil
	}
	if err != nil {
		return User{}, false, fmt.Errorf("check bootstrap admin: %w", err)
	}
	count, err := countActiveLocalAdmins(ctx, q)
	if err != nil {
		return User{}, false, err
	}
	applyIsLastAdmin(&existing, count)
	return existing, true, nil
}

func (s *Store) provisionBootstrapAdminTx(ctx context.Context, tx *sql.Tx, username, pwHash string) (User, error) {
	now := toNanos(s.now())
	existingByName, err := scanUser(tx.QueryRowContext(ctx,
		`SELECT `+userSelectCols+` FROM users WHERE LOWER(username) = LOWER(?)`, username,
	))
	if err == nil {
		if existingByName.AuthProvider == ProviderLocal {
			if _, err := tx.ExecContext(ctx,
				`UPDATE users SET role = ?, disabled = 0, password_hash = ?, updated_at = ? WHERE id = ?`,
				RoleAdmin, pwHash, now, existingByName.ID,
			); err != nil {
				return User{}, fmt.Errorf("reactivate bootstrap admin: %w", err)
			}
			return getUser(ctx, tx, existingByName.ID)
		}
		username, err = nextUniqueUsername(ctx, tx, username)
		if err != nil {
			return User{}, err
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return User{}, err
	}

	id := uuid.NewString()
	_, err = tx.ExecContext(ctx,
		`INSERT INTO users (id, username, display_name, email, role, auth_provider, oauth_subject, password_hash, disabled, created_at, updated_at)
		VALUES (?, ?, ?, '', ?, ?, '', ?, 0, ?, ?)`,
		id, username, "Administrator", RoleAdmin, ProviderLocal, pwHash, now, now,
	)
	if err != nil {
		return User{}, fmt.Errorf("insert bootstrap admin: %w", err)
	}
	return getUser(ctx, tx, id)
}

// CreateUser inserts a new local or OAuth2 user account.
func (s *Store) CreateUser(ctx context.Context, in CreateUserInput) (User, error) {
	username := strings.TrimSpace(in.Username)
	if username == "" {
		return User{}, fmt.Errorf("%w: username is required", ErrInvalid)
	}
	provider := strings.TrimSpace(in.AuthProvider)
	if provider == "" {
		provider = ProviderLocal
	}
	if provider != ProviderLocal && provider != ProviderOAuth2 {
		return User{}, fmt.Errorf("%w: auth_provider %q", ErrInvalid, provider)
	}
	role := strings.TrimSpace(in.Role)
	if role == "" {
		role = RoleViewer
	}
	if !isValidRole(role) {
		return User{}, fmt.Errorf("%w: role %q", ErrInvalid, role)
	}
	if provider == ProviderLocal && strings.TrimSpace(in.PasswordHash) == "" {
		return User{}, fmt.Errorf("%w: password hash is required for local users", ErrInvalid)
	}
	if provider == ProviderOAuth2 && strings.TrimSpace(in.OAuthSubject) == "" {
		return User{}, fmt.Errorf("%w: oauth_subject is required for oauth2 users", ErrInvalid)
	}
	displayName := strings.TrimSpace(in.DisplayName)
	if displayName == "" {
		displayName = username
	}

	var created User
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		var existing int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE LOWER(username) = LOWER(?)`, username).Scan(&existing); err != nil {
			return err
		}
		if existing > 0 {
			return fmt.Errorf("%w: username %q already exists", ErrConflict, username)
		}
		if provider == ProviderOAuth2 {
			var subCount int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE auth_provider = ? AND oauth_subject = ?`, ProviderOAuth2, in.OAuthSubject).Scan(&subCount); err != nil {
				return err
			}
			if subCount > 0 {
				return fmt.Errorf("%w: oauth subject already registered", ErrConflict)
			}
		}
		id := uuid.NewString()
		now := toNanos(s.now())
		_, err := tx.ExecContext(ctx,
			`INSERT INTO users (id, username, display_name, email, role, auth_provider, oauth_subject, password_hash, disabled, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, username, displayName, strings.TrimSpace(in.Email), role, provider,
			strings.TrimSpace(in.OAuthSubject), in.PasswordHash, boolInt(in.Disabled), now, now,
		)
		if err != nil {
			return fmt.Errorf("insert user: %w", err)
		}
		created, err = getUser(ctx, tx, id)
		return err
	})
	return created, err
}

// UpsertOAuth2User creates or updates an OAuth2 user keyed by oauth_subject.
func (s *Store) UpsertOAuth2User(ctx context.Context, subject, email, username, displayName, role string) (User, error) {
	subject = strings.TrimSpace(subject)
	if subject == "" {
		return User{}, fmt.Errorf("%w: oauth subject is required", ErrInvalid)
	}
	if !isValidRole(role) {
		role = RoleViewer
	}
	email = strings.TrimSpace(email)
	displayName = strings.TrimSpace(displayName)
	username = strings.TrimSpace(username)
	if username == "" {
		username = subject
	}
	if displayName == "" {
		displayName = username
	}

	var result User
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		now := toNanos(s.now())
		existing, err := scanUser(tx.QueryRowContext(ctx,
			`SELECT `+userSelectCols+` FROM users WHERE auth_provider = ? AND oauth_subject = ?`,
			ProviderOAuth2, subject,
		))
		if err == nil {
			nextRole := existing.Role
			if nextRole == "" {
				nextRole = role
			}
			if role == RoleAdmin {
				nextRole = RoleAdmin
			}
			if _, err := tx.ExecContext(ctx,
				`UPDATE users SET email = ?, display_name = ?, role = ?, updated_at = ? WHERE id = ?`,
				email, displayName, nextRole, now, existing.ID,
			); err != nil {
				return fmt.Errorf("update oauth2 user: %w", err)
			}
			result, err = getUser(ctx, tx, existing.ID)
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}

		uniqueName, err := nextUniqueUsername(ctx, tx, username)
		if err != nil {
			return err
		}
		id := uuid.NewString()
		_, err = tx.ExecContext(ctx,
			`INSERT INTO users (id, username, display_name, email, role, auth_provider, oauth_subject, password_hash, disabled, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, '', 0, ?, ?)`,
			id, uniqueName, displayName, email, role, ProviderOAuth2, subject, now, now,
		)
		if err != nil {
			return fmt.Errorf("insert oauth2 user: %w", err)
		}
		result, err = getUser(ctx, tx, id)
		return err
	})
	return result, err
}

func nextUniqueUsername(ctx context.Context, q querier, base string) (string, error) {
	return nextUniqueName(base, func(candidate string) (bool, error) {
		var n int
		if err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM users WHERE LOWER(username) = LOWER(?)`, candidate).Scan(&n); err != nil {
			return false, err
		}
		return n > 0, nil
	})
}

func getUser(ctx context.Context, q querier, id string) (User, error) {
	u, err := scanUser(q.QueryRowContext(ctx, `SELECT `+userSelectCols+` FROM users WHERE id = ?`, id))
	if err != nil {
		return User{}, notFound(err, "user "+id)
	}
	count, err := countActiveLocalAdmins(ctx, q)
	if err != nil {
		return User{}, err
	}
	applyIsLastAdmin(&u, count)
	return u, nil
}

// GetUser returns a user by ID with IsLastAdmin populated.
func (s *Store) GetUser(ctx context.Context, id string) (User, error) {
	return getUser(ctx, s.db, id)
}

// GetUserByUsername looks up a user case-insensitively by username.
func (s *Store) GetUserByUsername(ctx context.Context, username string) (User, error) {
	u, err := scanUser(s.db.QueryRowContext(ctx,
		`SELECT `+userSelectCols+` FROM users WHERE LOWER(username) = LOWER(?)`, strings.TrimSpace(username),
	))
	if err != nil {
		return User{}, notFound(err, "user "+username)
	}
	count, err := countActiveLocalAdmins(ctx, s.db)
	if err != nil {
		return User{}, err
	}
	applyIsLastAdmin(&u, count)
	return u, nil
}

// ListUsers returns all users ordered by creation time with IsLastAdmin computed.
func (s *Store) ListUsers(ctx context.Context) ([]User, error) {
	count, err := countActiveLocalAdmins(ctx, s.db)
	if err != nil {
		return nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+userSelectCols+` FROM users ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer closeQuietly(rows)

	users := []User{}
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		applyIsLastAdmin(&u, count)
		users = append(users, u)
	}
	return users, rows.Err()
}

func resolveUserUpdate(cur User, upd UpdateUserInput) (User, error) {
	next := cur
	if upd.DisplayName != nil {
		next.DisplayName = strings.TrimSpace(*upd.DisplayName)
	}
	if upd.Email != nil {
		next.Email = strings.TrimSpace(*upd.Email)
	}
	if upd.Role != nil {
		role := strings.TrimSpace(*upd.Role)
		if !isValidRole(role) {
			return User{}, fmt.Errorf("%w: role %q", ErrInvalid, role)
		}
		next.Role = role
	}
	if upd.PasswordHash != nil {
		if cur.AuthProvider != ProviderLocal {
			return User{}, fmt.Errorf("%w: cannot set password on non-local user", ErrInvalid)
		}
		if strings.TrimSpace(*upd.PasswordHash) == "" {
			return User{}, fmt.Errorf("%w: password hash cannot be empty", ErrInvalid)
		}
		next.PasswordHash = *upd.PasswordHash
	}
	if upd.Disabled != nil {
		next.Disabled = *upd.Disabled
	}
	return next, nil
}

// UpdateUser updates an existing user while enforcing the invariant that at
// least one active local admin must remain.
func (s *Store) UpdateUser(ctx context.Context, id string, upd UpdateUserInput) (User, error) {
	var updated User
	var evictedSessions []string
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		cur, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		next, err := resolveUserUpdate(cur, upd)
		if err != nil {
			return err
		}
		if isActiveLocalAdmin(cur) && !isActiveLocalAdmin(next) {
			count, err := countActiveLocalAdmins(ctx, tx)
			if err != nil {
				return err
			}
			if count <= 1 {
				return ErrLastAdmin
			}
		}
		_, err = tx.ExecContext(ctx,
			`UPDATE users SET display_name = ?, email = ?, role = ?, password_hash = ?, disabled = ?, updated_at = ? WHERE id = ?`,
			next.DisplayName, next.Email, next.Role, next.PasswordHash, boolInt(next.Disabled), toNanos(s.now()), id,
		)
		if err != nil {
			return fmt.Errorf("update user: %w", err)
		}
		if next.Disabled {
			evictedSessions, err = queryStrings(ctx, tx, `SELECT id FROM user_sessions WHERE user_id = ?`, id)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `DELETE FROM user_sessions WHERE user_id = ?`, id); err != nil {
				return fmt.Errorf("revoke disabled user sessions: %w", err)
			}
		}
		updated, err = getUser(ctx, tx, id)
		return err
	})
	if err != nil {
		return User{}, err
	}
	s.sessionSeen.forget(evictedSessions...)
	return updated, nil
}

// TouchUserLastLogin records the current timestamp on users.last_login_at.
func (s *Store) TouchUserLastLogin(ctx context.Context, id string) error {
	now := toNanos(s.now())
	res, err := s.db.ExecContext(ctx, `UPDATE users SET last_login_at = ?, updated_at = ? WHERE id = ?`, now, now, id)
	if err != nil {
		return fmt.Errorf("touch user last_login_at: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("user %s: %w", id, ErrNotFound)
	}
	return nil
}

// DeleteUser removes a user unless doing so would leave zero active local admins.
func (s *Store) DeleteUser(ctx context.Context, id string) error {
	var evictedSessions []string
	err := s.withTx(ctx, func(ctx context.Context, tx *sql.Tx) error {
		cur, err := getUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if isActiveLocalAdmin(cur) {
			count, err := countActiveLocalAdmins(ctx, tx)
			if err != nil {
				return err
			}
			if count <= 1 {
				return ErrLastAdmin
			}
		}
		evictedSessions, err = queryStrings(ctx, tx, `SELECT id FROM user_sessions WHERE user_id = ?`, id)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id)
		return err
	})
	if err != nil {
		return err
	}
	s.sessionSeen.forget(evictedSessions...)
	return nil
}
