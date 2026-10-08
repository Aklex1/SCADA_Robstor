// Package auth: password hashing, JWT sessions, role checks.
package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"
)

// Roles, lowest to highest. Scoped roles act only in their locations (users.locations).
const (
	Viewer        = "viewer"         // read-only (scoped)
	User          = "user"           // switch own chosen devices (scoped, typically the office)
	LocAdmin      = "location_admin" // commands, modes, schedules, setpoints, alarm ack — in own locations
	BuildingAdmin = "building_admin" // the same for all floors and locations
	Admin         = "admin"          // + devices, controllers, structure, automation, users, settings
	Tablet        = "tablet"         // wall tablet: one location, PIN login, no logout, commands only

	Operator = LocAdmin // legacy name used by handlers: "can operate"
)

var rank = map[string]int{Viewer: 1, User: 2, Tablet: 2, LocAdmin: 3, BuildingAdmin: 4, Admin: 5}

// Scoped roles see and control only their own locations.
func Scoped(role string) bool {
	return role == Viewer || role == User || role == LocAdmin || role == Tablet
}

func ValidRole(r string) bool { return rank[r] > 0 }

func Allows(role, need string) bool { return rank[role] >= rank[need] }

type Claims struct {
	UID  int64  `json:"uid"`
	Role string `json:"role"`
	Name string `json:"name"`
	// Scope "widget": a desktop widget's long-lived token — only the widget API and device commands
	Scope string `json:"scope,omitempty"`
	jwt.RegisteredClaims
}

type Auth struct {
	secret []byte
	ttl    time.Duration
}

func New(secret string, ttl time.Duration) *Auth { return &Auth{secret: []byte(secret), ttl: ttl} }

func RandomSecret(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func Hash(pw string) (string, error) {
	if len(pw) < 6 {
		return "", errors.New("пароль короче 6 символов")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(b), err
}

// HashPIN: tablets log in with 4–8 digits (brute force is limited by the account lockout).
func HashPIN(pin string) (string, error) {
	if len(pin) < 4 || len(pin) > 8 || strings.Trim(pin, "0123456789") != "" {
		return "", errors.New("PIN — от 4 до 8 цифр")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(pin), bcrypt.DefaultCost)
	return string(b), err
}

func Check(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

func (a *Auth) Issue(uid int64, username, role string) (string, time.Time, error) {
	ttl := a.ttl
	if role == Tablet {
		ttl = 365 * 24 * time.Hour // wall tablet stays signed in; revoked by PIN change / deactivation
	}
	exp := time.Now().Add(ttl)
	c := Claims{UID: uid, Role: role, Name: username, RegisteredClaims: jwt.RegisteredClaims{
		Subject: username, ExpiresAt: jwt.NewNumericDate(exp), IssuedAt: jwt.NewNumericDate(time.Now())}}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(a.secret)
	return s, exp, err
}

// IssueWidget: a token for the Windows desktop widget (a year; revoked by the user's password change or deactivation).
func (a *Auth) IssueWidget(uid int64, username, role string) (string, time.Time, error) {
	exp := time.Now().Add(365 * 24 * time.Hour)
	c := Claims{UID: uid, Role: role, Name: username, Scope: "widget", RegisteredClaims: jwt.RegisteredClaims{
		Subject: username, ExpiresAt: jwt.NewNumericDate(exp), IssuedAt: jwt.NewNumericDate(time.Now())}}
	s, err := jwt.NewWithClaims(jwt.SigningMethodHS256, c).SignedString(a.secret)
	return s, exp, err
}

func (a *Auth) Parse(tok string) (*Claims, error) {
	c := &Claims{}
	_, err := jwt.ParseWithClaims(tok, c, func(t *jwt.Token) (any, error) {
		if t.Method != jwt.SigningMethodHS256 {
			return nil, fmt.Errorf("unexpected signing method")
		}
		return a.secret, nil
	})
	if err != nil {
		return nil, err
	}
	return c, nil
}

type ctxKey struct{}

func FromContext(ctx context.Context) *Claims {
	c, _ := ctx.Value(ctxKey{}).(*Claims)
	return c
}

// Middleware accepts "Authorization: Bearer <jwt>" or ?token=<jwt> (WebSocket).
func (a *Auth) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if tok == "" {
			tok = r.URL.Query().Get("token")
		}
		c, err := a.Parse(tok)
		if tok == "" || err != nil {
			http.Error(w, `{"error":"требуется вход"}`, http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, c)))
	})
}
