package migrate

import (
	"errors"
	"net"
	"net/url"
	"os"
	"strings"

	secretsenv "github.com/hugo-ai/hugo/internal/secrets/env"
)

// ResolveDSN resolves a database connection string with single-source
// precedence:
//
//  1. explicitDSN (--dsn flag)
//  2. DATABASE_URL from lookupEnv (caller environment)
//  3. POSTGRES_* from lookupEnv (postgres dialect only), falling back per-key
//     to envFile (when non-empty) and finally host-local defaults
//     (127.0.0.1:5432, user/pass/db "hugo", sslmode=disable), with proper URL
//     percent-encoding via url.UserPassword.
//  4. POSTGRES_* (host-local) or DATABASE_URL from envFile (when non-empty).
//
// Because config/local.env defines DATABASE_URL with the in-network Compose
// hostname "postgres" alongside POSTGRES_* keys for host tools, ResolveDSN
// prefers POSTGRES_* keys from envFile (defaulting host to 127.0.0.1) over an
// envFile DATABASE_URL whenever POSTGRES_* keys are present and the caller did
// not export DATABASE_URL in the process environment.
func ResolveDSN(explicitDSN, envFile string, dialect Dialect, lookupEnv func(string) (string, bool)) (string, error) {
	if v := strings.TrimSpace(explicitDSN); v != "" {
		return v, nil
	}
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	if v, ok := lookupEnv("DATABASE_URL"); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v), nil
	}

	pgKeys := []string{
		"POSTGRES_HOST",
		"POSTGRES_PORT",
		"POSTGRES_USER",
		"POSTGRES_PASSWORD",
		"POSTGRES_DB",
		"POSTGRES_SSLMODE",
	}

	callerHasPG := false
	if dialect == DialectPostgres {
		for _, k := range pgKeys {
			if _, ok := envValue(lookupEnv, k); ok {
				callerHasPG = true
				break
			}
		}
	}

	var fileVals map[string]string
	if trimmedFile := strings.TrimSpace(envFile); trimmedFile != "" {
		parsed, err := ParseEnvFile(trimmedFile)
		if err != nil {
			if !(callerHasPG && errors.Is(err, os.ErrNotExist)) {
				return "", err
			}
		} else {
			fileVals = parsed
		}
	}

	if dialect == DialectPostgres {
		anyPG := callerHasPG
		if !anyPG {
			for _, k := range pgKeys {
				if fileValue(fileVals, k) != "" {
					anyPG = true
					break
				}
			}
		}

		if anyPG {
			get := func(key, fallback string) string {
				if v, ok := envValue(lookupEnv, key); ok {
					return v
				}
				if v := fileValue(fileVals, key); v != "" {
					return v
				}
				return fallback
			}

			host := get("POSTGRES_HOST", "127.0.0.1")
			port := get("POSTGRES_PORT", "5432")
			user := get("POSTGRES_USER", "hugo")
			pass := get("POSTGRES_PASSWORD", "hugo")
			dbName := get("POSTGRES_DB", "hugo")
			sslMode := get("POSTGRES_SSLMODE", "disable")

			u := &url.URL{
				Scheme: "postgres",
				User:   url.UserPassword(user, pass),
				Host:   net.JoinHostPort(host, port),
				Path:   "/" + dbName,
			}
			q := u.Query()
			q.Set("sslmode", sslMode)
			u.RawQuery = q.Encode()
			return u.String(), nil
		}
	}

	if v := strings.TrimSpace(fileVals["DATABASE_URL"]); v != "" {
		return v, nil
	}

	return "", errors.New("database DSN not configured: pass --dsn or set DATABASE_URL (or POSTGRES_* for postgres)")
}

// ParseEnvFile parses a dotenv file using HUGO's canonical dotenv parser in
// internal/secrets/env (handling inline '#' comments, single/double quotes,
// escape sequences, export prefixes, and __GENERATE*__ placeholders).
func ParseEnvFile(filePath string) (map[string]string, error) {
	return secretsenv.ParseEnvFile(filePath)
}

func envValue(lookupEnv func(string) (string, bool), key string) (string, bool) {
	v, ok := lookupEnv(key)
	if !ok {
		return "", false
	}
	if key == "POSTGRES_PASSWORD" {
		return v, v != ""
	}
	v = strings.TrimSpace(v)
	return v, v != ""
}

func fileValue(vals map[string]string, key string) string {
	v := vals[key]
	if key == "POSTGRES_PASSWORD" {
		return v
	}
	return strings.TrimSpace(v)
}
