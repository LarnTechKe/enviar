package enviar

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/gomodule/redigo/redis"
)

// Config holds the Redis connection and worker pool configuration.
type Config struct {
	Namespace   string // Redis key namespace (e.g. "myapp-work").
	RedisURL    string // "host:port" or "redis://:password@host:port".
	RedisDB     int    // Redis database number (0–15); ignored for redis:// URLs.
	Concurrency uint   // Number of concurrent workers (default 10).
}

// LoadEnv builds a Config from environment variables:
//
//   - ENVIAR_NAMESPACE   (default "enviar")
//   - ENVIAR_REDIS_URL   (default "localhost:6379") — supports redis:// URLs
//   - ENVIAR_REDIS_DB    (default "0")
//   - ENVIAR_CONCURRENCY (default "10")
func LoadEnv() Config {
	return Config{
		Namespace:   envOrDefault("ENVIAR_NAMESPACE", "enviar"),
		RedisURL:    envOrDefault("ENVIAR_REDIS_URL", "localhost:6379"),
		RedisDB:     envOrDefaultInt("ENVIAR_REDIS_DB", 0),
		Concurrency: uint(envOrDefaultInt("ENVIAR_CONCURRENCY", 10)),
	}
}

// Timeouts applied to every Redis connection the pool opens. Without them a
// Redis that accepts connections but stops answering blocks callers forever.
// The work library issues no blocking commands (no BLPOP and the like), so a
// read timeout only ever cuts off a command that got no reply.
var (
	redisConnectTimeout = 5 * time.Second
	redisReadTimeout    = 10 * time.Second
	redisWriteTimeout   = 10 * time.Second
)

// NewPool creates a *redis.Pool from the configuration.
// It supports both plain "host:port" and full "redis://" URLs.
//
// Connections are opened with connect, read and write timeouts. Dial errors
// name the Redis host and port only, never the URL, which may carry a password.
func (c Config) NewPool() *redis.Pool {
	isURL := strings.HasPrefix(c.RedisURL, "redis://") ||
		strings.HasPrefix(c.RedisURL, "rediss://")

	return &redis.Pool{
		MaxActive:   20,
		MaxIdle:     10,
		IdleTimeout: 240 * time.Second,
		Wait:        true,
		Dial: func() (redis.Conn, error) {
			target, secrets, err := redisTarget(c.RedisURL, isURL)
			if err != nil {
				return nil, err
			}

			opts := []redis.DialOption{
				redis.DialConnectTimeout(redisConnectTimeout),
				redis.DialReadTimeout(redisReadTimeout),
				redis.DialWriteTimeout(redisWriteTimeout),
			}

			var conn redis.Conn
			if isURL {
				conn, err = redis.DialURL(c.RedisURL, opts...)
			} else {
				conn, err = redis.Dial("tcp", c.RedisURL, opts...)
			}
			if err != nil {
				return nil, newDialError(target, secrets, err)
			}

			// SELECT db only for plain host:port — redis:// URLs carry it in the path.
			if !isURL && c.RedisDB != 0 {
				if _, err := conn.Do("SELECT", c.RedisDB); err != nil {
					conn.Close()
					return nil, fmt.Errorf("redis select db %d: %w", c.RedisDB, err)
				}
			}
			return conn, nil
		},
		TestOnBorrow: func(c redis.Conn, t time.Time) error {
			if time.Since(t) < time.Minute {
				return nil
			}
			_, err := c.Do("PING")
			return err
		},
	}
}

// redisTarget returns the "host:port" a Redis URL or address points at, for
// use in error messages, and the parts of it that must never appear in one.
// When the value cannot be parsed the error says so without repeating it:
// the parser's own error quotes its input, password included.
func redisTarget(raw string, isURL bool) (target string, secrets []string, err error) {
	if !isURL {
		if _, _, splitErr := net.SplitHostPort(raw); splitErr != nil {
			return "", nil, errors.New("redis dial: the Redis address is not a valid host:port (value withheld)")
		}
		return raw, nil, nil
	}

	u, parseErr := url.Parse(raw)
	if parseErr != nil || u.Host == "" {
		return "", nil, errors.New("redis dial: the Redis URL could not be parsed (value withheld)")
	}

	secrets = []string{raw}
	if u.User != nil {
		if encoded := u.User.String(); encoded != "" {
			secrets = append(secrets, encoded)
		}
		if password, ok := u.User.Password(); ok && password != "" {
			secrets = append(secrets, password)
		}
	}
	return u.Host, secrets, nil
}

// dialError reports a failed connection by host and port.
type dialError struct {
	msg   string
	cause error
}

func (e *dialError) Error() string { return e.msg }

// Unwrap returns the underlying error, unless its text contains part of the
// Redis URL, in which case it is withheld.
func (e *dialError) Unwrap() error { return e.cause }

func newDialError(target string, secrets []string, cause error) error {
	text := cause.Error()
	clean := text
	for _, secret := range secrets {
		clean = strings.ReplaceAll(clean, secret, "[redacted]")
	}
	e := &dialError{msg: fmt.Sprintf("redis dial %s: %s", target, clean)}
	if clean == text {
		e.cause = cause
	}
	return e
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envOrDefaultInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}
