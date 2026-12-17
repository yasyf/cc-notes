package store

import (
	"context"
	"maps"
	"os"
)

type (
	workdirKey struct{}
	sessionKey struct{}
	callEnvKey struct{}
)

// WithWorkdir attaches a per-call working directory to ctx.
func WithWorkdir(ctx context.Context, dir string) context.Context {
	if dir == "" {
		return ctx
	}
	return context.WithValue(ctx, workdirKey{}, dir)
}

// Workdir returns the per-call working directory carried by ctx, if any.
func Workdir(ctx context.Context) (string, bool) {
	dir, ok := ctx.Value(workdirKey{}).(string)
	return dir, ok && dir != ""
}

// WithSession attaches a per-call session identifier override to ctx.
func WithSession(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, sessionKey{}, id)
}

func sessionOverride(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(sessionKey{}).(string)
	return id, ok && id != ""
}

// WithCallEnv attaches a copy of env as per-call environment overrides on ctx.
func WithCallEnv(ctx context.Context, env map[string]string) context.Context {
	if len(env) == 0 {
		return ctx
	}
	copied := make(map[string]string, len(env))
	maps.Copy(copied, env)
	return context.WithValue(ctx, callEnvKey{}, copied)
}

// LookupCallEnv looks up key in the per-call environment attached to ctx.
func LookupCallEnv(ctx context.Context, key string) (string, bool) {
	if env, ok := ctx.Value(callEnvKey{}).(map[string]string); ok {
		if value, exists := env[key]; exists {
			return value, true
		}
	}
	return "", false
}

// LookupEnv looks up key in the per-call environment on ctx, falling back to os.LookupEnv.
func LookupEnv(ctx context.Context, key string) (string, bool) {
	if value, ok := LookupCallEnv(ctx, key); ok {
		return value, true
	}
	return os.LookupEnv(key)
}
