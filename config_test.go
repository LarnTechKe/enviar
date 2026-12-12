package enviar

import (
	"errors"
	"net"
	"os"
	"strings"
	"testing"
	"time"
)

func TestLoadEnv_Defaults(t *testing.T) {
	// Clear any existing env vars.
	for _, key := range []string{
		"ENVIAR_NAMESPACE",
		"ENVIAR_REDIS_URL",
		"ENVIAR_REDIS_DB",
		"ENVIAR_CONCURRENCY",
	} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}

	cfg := LoadEnv()

	if cfg.Namespace != "enviar" {
		t.Errorf("Namespace = %q, want %q", cfg.Namespace, "enviar")
	}
	if cfg.RedisURL != "localhost:6379" {
		t.Errorf("RedisURL = %q, want %q", cfg.RedisURL, "localhost:6379")
	}
	if cfg.RedisDB != 0 {
		t.Errorf("RedisDB = %d, want 0", cfg.RedisDB)
	}
	if cfg.Concurrency != 10 {
		t.Errorf("Concurrency = %d, want 10", cfg.Concurrency)
	}
}

func TestLoadEnv_CustomValues(t *testing.T) {
	t.Setenv("ENVIAR_NAMESPACE", "myapp")
	t.Setenv("ENVIAR_REDIS_URL", "redis://:secret@redis.example.com:6380")
	t.Setenv("ENVIAR_REDIS_DB", "3")
	t.Setenv("ENVIAR_CONCURRENCY", "25")

	cfg := LoadEnv()

	if cfg.Namespace != "myapp" {
		t.Errorf("Namespace = %q, want %q", cfg.Namespace, "myapp")
	}
	if cfg.RedisURL != "redis://:secret@redis.example.com:6380" {
		t.Errorf("RedisURL = %q, want custom URL", cfg.RedisURL)
	}
	if cfg.RedisDB != 3 {
		t.Errorf("RedisDB = %d, want 3", cfg.RedisDB)
	}
	if cfg.Concurrency != 25 {
		t.Errorf("Concurrency = %d, want 25", cfg.Concurrency)
	}
}

func TestLoadEnv_InvalidInt_FallsBackToDefault(t *testing.T) {
	t.Setenv("ENVIAR_REDIS_DB", "not-a-number")
	t.Setenv("ENVIAR_CONCURRENCY", "abc")

	cfg := LoadEnv()

	if cfg.RedisDB != 0 {
		t.Errorf("RedisDB = %d, want 0 (fallback)", cfg.RedisDB)
	}
	if cfg.Concurrency != 10 {
		t.Errorf("Concurrency = %d, want 10 (fallback)", cfg.Concurrency)
	}
}

func TestEnvOrDefault(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		envVal   string
		fallback string
		want     string
	}{
		{"env set", "TEST_KEY_1", "value", "default", "value"},
		{"env empty", "TEST_KEY_2", "", "default", "default"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envVal != "" {
				t.Setenv(tt.key, tt.envVal)
			} else {
				os.Unsetenv(tt.key)
			}
			got := envOrDefault(tt.key, tt.fallback)
			if got != tt.want {
				t.Errorf("envOrDefault(%q, %q) = %q, want %q",
					tt.key, tt.fallback, got, tt.want)
			}
		})
	}
}

func TestEnvOrDefaultInt(t *testing.T) {
	tests := []struct {
		name     string
		key      string
		envVal   string
		fallback int
		want     int
	}{
		{"valid int", "TEST_INT_1", "42", 0, 42},
		{"invalid int", "TEST_INT_2", "xyz", 5, 5},
		{"empty env", "TEST_INT_3", "", 7, 7},
		{"negative int", "TEST_INT_4", "-3", 0, -3},
		{"zero", "TEST_INT_5", "0", 99, 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.envVal != "" {
				t.Setenv(tt.key, tt.envVal)
			} else {
				os.Unsetenv(tt.key)
			}
			got := envOrDefaultInt(tt.key, tt.fallback)
			if got != tt.want {
				t.Errorf("envOrDefaultInt(%q, %d) = %d, want %d",
					tt.key, tt.fallback, got, tt.want)
			}
		})
	}
}

func TestConfig_NewPool_PlainAddress(t *testing.T) {
	cfg := Config{
		Namespace:   "test",
		RedisURL:    "localhost:6379",
		RedisDB:     0,
		Concurrency: 5,
	}
	pool := cfg.NewPool()
	if pool == nil {
		t.Fatal("NewPool returned nil")
	}
	if pool.MaxActive != 20 {
		t.Errorf("MaxActive = %d, want 20", pool.MaxActive)
	}
	if pool.MaxIdle != 10 {
		t.Errorf("MaxIdle = %d, want 10", pool.MaxIdle)
	}
	if !pool.Wait {
		t.Error("Wait should be true")
	}
}

func TestConfig_NewPool_RedisURL(t *testing.T) {
	cfg := Config{
		Namespace:   "test",
		RedisURL:    "redis://:password@redis.example.com:6380/2",
		Concurrency: 5,
	}
	pool := cfg.NewPool()
	if pool == nil {
		t.Fatal("NewPool returned nil")
	}
}

func TestConfig_NewPool_RedissURL(t *testing.T) {
	cfg := Config{
		Namespace:   "test",
		RedisURL:    "rediss://:password@redis.example.com:6380/2",
		Concurrency: 5,
	}
	pool := cfg.NewPool()
	if pool == nil {
		t.Fatal("NewPool returned nil")
	}
}

// A closed local port: dialing it fails at once without leaving the machine.
func closedLocalAddr(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()
	return addr
}

func dialErr(t *testing.T, redisURL string) error {
	t.Helper()
	pool := Config{RedisURL: redisURL}.NewPool()
	defer pool.Close()
	conn := pool.Get()
	defer conn.Close()
	_, err := conn.Do("PING")
	if err == nil {
		t.Fatalf("expected a dial error")
	}
	return err
}

func TestNewPool_DialErrorNamesHostNotPassword(t *testing.T) {
	const password = "S3cretPassw0rd"
	addr := closedLocalAddr(t)

	err := dialErr(t, "redis://user:"+password+"@"+addr+"/2")
	if strings.Contains(err.Error(), password) || strings.Contains(err.Error(), "user:") {
		t.Errorf("dial error contains credentials: %v", err)
	}
	if !strings.Contains(err.Error(), addr) {
		t.Errorf("dial error = %q, want it to name %s", err, addr)
	}
	// The cause stays reachable when it holds no part of the URL.
	var netErr net.Error
	if !errors.As(err, &netErr) {
		t.Errorf("dial error does not wrap the network error: %v", err)
	}
	for e := err; e != nil; e = errors.Unwrap(e) {
		if strings.Contains(e.Error(), password) {
			t.Errorf("an error in the chain contains the password: %v", e)
		}
	}
}

func TestNewPool_UnparseableURLIsNotEchoed(t *testing.T) {
	const password = "S3cretPassw0rd"
	for _, redisURL := range []string{
		"redis://:" + password + "%zz@127.0.0.1:1",       // bad escape: url.Parse quotes its input
		"redis://:" + password + "@127.0.0.1:notaport/0", // bad port
		"redis://:" + password + "\x7f@127.0.0.1:1",      // control character
		"user:" + password + "@127.0.0.1:1",              // credentials without a scheme
		password,                                         // not an address at all
		password + "@127.0.0.1:1",                        // a bare password in front of the host
		"redis://127.0.0.1:1/" + password,                // a password where the database belongs
		"redis://127.0.0.1:1/0/" + password,              // a path that is more than a database
	} {
		err := dialErr(t, redisURL)
		for e := err; e != nil; e = errors.Unwrap(e) {
			if strings.Contains(e.Error(), password) {
				t.Errorf("error for an unparseable value contains the password: %v", e)
			}
		}
	}
}

func TestRedisTarget(t *testing.T) {
	tests := []struct {
		raw    string
		isURL  bool
		target string
	}{
		{"localhost:6379", false, "localhost:6379"},
		{"redis://localhost:6379", true, "localhost:6379"},
		{"redis://:pw@redis.internal:6380/3", true, "redis.internal:6380"},
		{"rediss://user:pw@[::1]:6379", true, "[::1]:6379"},
	}
	for _, tt := range tests {
		target, _, err := redisTarget(tt.raw, tt.isURL)
		if err != nil || target != tt.target {
			t.Errorf("redisTarget(%q) = %q, %v; want %q", tt.raw, target, err, tt.target)
		}
	}
}

// A server that accepts connections and never answers must not block a
// caller forever.
func TestNewPool_ReadTimeout(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				<-stop
				conn.Close()
			}()
		}
	}()

	oldRead, oldWrite := redisReadTimeout, redisWriteTimeout
	redisReadTimeout, redisWriteTimeout = 200*time.Millisecond, 200*time.Millisecond
	defer func() { redisReadTimeout, redisWriteTimeout = oldRead, oldWrite }()

	pool := Config{RedisURL: l.Addr().String()}.NewPool()
	defer pool.Close()

	done := make(chan error, 1)
	go func() {
		conn := pool.Get()
		defer conn.Close()
		_, err := conn.Do("PING")
		done <- err
	}()

	select {
	case err := <-done:
		var netErr net.Error
		if !errors.As(err, &netErr) || !netErr.Timeout() {
			t.Errorf("PING error = %v, want a timeout", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("PING against a silent server did not time out")
	}
}

// The read timeout must stay well above the time a script can take: cutting
// off the reply to the fetch script strands the job it returned.
func TestRedisTimeouts(t *testing.T) {
	if redisConnectTimeout != 5*time.Second {
		t.Errorf("connect timeout = %s, want 5s", redisConnectTimeout)
	}
	if redisReadTimeout != 30*time.Second {
		t.Errorf("read timeout = %s, want 30s", redisReadTimeout)
	}
	if redisWriteTimeout != 10*time.Second {
		t.Errorf("write timeout = %s, want 10s", redisWriteTimeout)
	}
}

func TestRedisTarget_WithheldValues(t *testing.T) {
	const password = "S3cretPassw0rd"
	tests := []struct {
		raw   string
		isURL bool
	}{
		{password + "@redis.internal:6379", false},
		{"user:" + password + "@redis.internal:6379", false},
		{"redis://redis.internal:6379/" + password, true},
		{"redis://redis.internal:6379/1/" + password, true},
		{"redis://redis.internal:6379/99999999999999999999", true}, // an all-digit secret, too long for a database
	}
	for _, tt := range tests {
		target, secrets, err := redisTarget(tt.raw, tt.isURL)
		if err == nil {
			t.Errorf("redisTarget(%q) = %q, %q; want an error", tt.raw, target, secrets)
			continue
		}
		if strings.Contains(err.Error(), password) {
			t.Errorf("redisTarget error contains the password: %v", err)
		}
	}

	// Database paths keep working.
	for _, raw := range []string{"redis://h:6379", "redis://h:6379/", "redis://h:6379/0", "redis://:pw@h:6379/15"} {
		if _, _, err := redisTarget(raw, true); err != nil {
			t.Errorf("redisTarget(%q): %v", raw, err)
		}
	}
}
