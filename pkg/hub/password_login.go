package hub

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultUIPassword = "admin"

	passwordSessionPrefix = "pw1."
	passwordSessionExpiry = 7 * 24 * time.Hour

	maxFailedLogins     = 10
	failedLoginInterval = 5 * time.Minute
)

func secureEqual(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// passwordSessionMAC signs a session's expiry. Its key depends on the UI
// password, so changing the password ends every session opened with the old one.
func passwordSessionMAC(secret, password, expiry string) string {
	key := hmac.New(sha256.New, []byte(secret))
	key.Write([]byte("elasticclaw:password-session:" + password))
	mac := hmac.New(sha256.New, key.Sum(nil))
	mac.Write([]byte(expiry))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func signPasswordSession(secret, password string, expires time.Time) string {
	expiry := strconv.FormatInt(expires.Unix(), 10)
	return passwordSessionPrefix + expiry + "." + passwordSessionMAC(secret, password, expiry)
}

func validPasswordSession(secret, password, token string, now time.Time) bool {
	rest, ok := strings.CutPrefix(token, passwordSessionPrefix)
	if !ok || secret == "" {
		return false
	}
	expiry, mac, ok := strings.Cut(rest, ".")
	if !ok || !secureEqual(mac, passwordSessionMAC(secret, password, expiry)) {
		return false
	}
	unix, err := strconv.ParseInt(expiry, 10, 64)
	return err == nil && now.Unix() < unix
}

func (s *Server) passwordLoginDisabled() bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.hubCfg.Auth != nil && s.hubCfg.Auth.DisablePasswordAuth
}

func (s *Server) isHubToken(token string) bool {
	s.mu.RLock()
	hubToken := s.hubCfg.Token
	s.mu.RUnlock()
	return hubToken != "" && secureEqual(token, hubToken)
}

// isPasswordSession reports whether token is a session from handleWebLogin. It
// grants what the hub token does, but expires.
func (s *Server) isPasswordSession(token string) bool {
	return !s.passwordLoginDisabled() &&
		validPasswordSession(s.webSessionSecret(), s.resolveUIPassword(), token, time.Now())
}

// failedLogins counts wrong passwords per client. All counts reset together at
// the end of each interval, which also bounds the map.
type failedLogins struct {
	mu      sync.Mutex
	started time.Time
	counts  map[string]int
}

// check runs matches unless the client has too many recent failures, and
// records the outcome.
func (f *failedLogins) check(client string, now time.Time, matches func() bool) (ok, limited bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.counts == nil || now.Sub(f.started) >= failedLoginInterval {
		f.started, f.counts = now, map[string]int{}
	}
	if f.counts[client] >= maxFailedLogins {
		return false, true
	}
	if matches() {
		return true, false
	}
	f.counts[client]++
	return false, false
}

func remoteIP(r *http.Request) net.IP {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return net.ParseIP(host)
}

func forwardedFor(r *http.Request) []string {
	var hops []string
	for _, hop := range strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",") {
		if hop = strings.TrimSpace(hop); hop != "" {
			hops = append(hops, hop)
		}
	}
	return hops
}

// loginClient identifies who is logging in. Behind a local reverse proxy that
// is the address the proxy appended; earlier entries come from the client.
func loginClient(r *http.Request) string {
	ip := remoteIP(r)
	if ip == nil {
		return r.RemoteAddr
	}
	if hops := forwardedFor(r); len(hops) > 0 && (ip.IsLoopback() || ip.IsPrivate()) {
		if forwarded := net.ParseIP(hops[len(hops)-1]); forwarded != nil {
			return forwarded.String()
		}
	}
	return ip.String()
}

func isLoopbackHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.Trim(host, "[]"))
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// isLocalRequest reports whether the request was made on the hub's own machine:
// every address, the requested host, and any web page behind it are local.
func isLocalRequest(r *http.Request) bool {
	ip := remoteIP(r)
	if ip == nil || !ip.IsLoopback() || !isLoopbackHost(r.Host) {
		return false
	}
	for _, hop := range forwardedFor(r) {
		if !isLoopbackHost(hop) {
			return false
		}
	}
	if forwardedHost := r.Header.Get("X-Forwarded-Host"); forwardedHost != "" && !isLoopbackHost(forwardedHost) {
		return false
	}
	if origin := r.Header.Get("Origin"); origin != "" {
		u, err := url.Parse(origin)
		if err != nil || !isLoopbackHost(u.Host) {
			return false
		}
	}
	return true
}

func (s *Server) handleWebLogin(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if s.passwordLoginDisabled() {
		http.Error(w, "password login disabled", http.StatusForbidden)
		return
	}
	var body struct {
		Password string `json:"password"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&body); err != nil {
		http.Error(w, "invalid request", http.StatusBadRequest)
		return
	}
	password := s.resolveUIPassword()
	if password == defaultUIPassword && !isLocalRequest(r) {
		http.Error(w, "The default password only works on the hub's own machine. Set ui_password in hub.yaml.", http.StatusForbidden)
		return
	}
	client := loginClient(r)
	ok, limited := s.failedLogins.check(client, time.Now(), func() bool {
		return secureEqual(body.Password, password)
	})
	if limited {
		log.Printf("[auth] too many failed password logins from %s", client)
		w.Header().Set("Retry-After", strconv.Itoa(int(failedLoginInterval.Seconds())))
		http.Error(w, "Too many failed attempts. Try again in a few minutes.", http.StatusTooManyRequests)
		return
	}
	if !ok {
		http.Error(w, "invalid password", http.StatusUnauthorized)
		return
	}
	secret := s.webSessionSecret()
	if secret == "" {
		http.Error(w, "hub token is not configured", http.StatusServiceUnavailable)
		return
	}
	jsonOK(w, map[string]interface{}{
		"ok": true,
		// Named hubToken for the web UI, which sends it on every hub call.
		"hubToken": signPasswordSession(secret, password, time.Now().Add(passwordSessionExpiry)),
	})
}
