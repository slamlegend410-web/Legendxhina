package main

import (
	"crypto/subtle"
	"encoding/json"
	"net/http"
	"os"
	"strings"
)

// ==========================================
// 🔐 ADMIN PANEL AUTH
// ==========================================
// Admin key code mein hardcode nahi hai. Hosting par environment
// variable set karo:
//   ADMIN_KEY=tumhari-secret-key
// Agar ADMIN_KEY set nahi hai to admin APIs band rahen gi (503),
// taake koi bina key ke keys create/delete na kar sake.

func adminKeyFromEnv() string {
	return strings.TrimSpace(os.Getenv("ADMIN_KEY"))
}

// isValidAdminKey check karta hai ke di gayi key ADMIN_KEY se match karti hai.
func isValidAdminKey(key string) bool {
	expected := adminKeyFromEnv()
	if expected == "" || key == "" {
		return false
	}
	// Constant-time compare taake timing se key guess na ho sake.
	return subtle.ConstantTimeCompare([]byte(key), []byte(expected)) == 1
}

// requestAdminKey header se admin key nikalta hai.
// Panel "X-Admin-Key" bhejta hai, "Authorization: Bearer <key>" bhi chalega.
func requestAdminKey(r *http.Request) string {
	if key := strings.TrimSpace(r.Header.Get("X-Admin-Key")); key != "" {
		return key
	}
	if key := strings.TrimSpace(r.URL.Query().Get("key")); key != "" {
		return key
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(strings.ToLower(auth), "bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return ""
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{
		"status":  "error",
		"message": message,
	})
}

// requireAdmin middleware: sirf sahi ADMIN_KEY wali request aage jayegi.
func requireAdmin(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if adminKeyFromEnv() == "" {
			writeJSONError(w, http.StatusServiceUnavailable, "ADMIN_KEY environment variable set nahi hai. Hosting par ADMIN_KEY set karo, phir panel use hoga.")
			return
		}
		if !isValidAdminKey(requestAdminKey(r)) {
			writeJSONError(w, http.StatusUnauthorized, "Invalid admin key")
			return
		}
		next(w, r)
	}
}
