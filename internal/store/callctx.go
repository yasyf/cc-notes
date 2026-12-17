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

func WithWorkdir(ctx context.Context, dir string) context.Context {
	if dir == "" {
		return ctx
	}
	return context.WithValue(ctx, workdirKey{}, dir)
}

func Workdir(ctx context.Context) (string, bool) {
	dir, ok := ctx.Value(workdirKey{}).(string)
	return dir, ok && dir != ""
}

func WithSession(ctx context.Context, id string) context.Context {
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, sessionKey{}, id)
}

func SessionOverride(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(sessionKey{}).(string)
	return id, ok && id != ""
}

func WithCallEnv(ctx context.Context, env map[string]string) context.Context {
	if len(env) == 0 {
		return ctx
	}
	copied := make(map[string]string, len(env))
	maps.Copy(copied, env)
	return context.WithValue(ctx, callEnvKey{}, copied)
}

func CallEnv(ctx context.Context) map[string]string {
	env, _ := ctx.Value(callEnvKey{}).(map[string]string)
	return env
}

func LookupCallEnv(ctx context.Context, key string) (string, bool) {
	if env, ok := ctx.Value(callEnvKey{}).(map[string]string); ok {
		if value, exists := env[key]; exists {
			return value, true
		}
	}
	return "", false
}

func LookupEnv(ctx context.Context, key string) (string, bool) {
	if value, ok := LookupCallEnv(ctx, key); ok {
		return value, true
	}
	return os.LookupEnv(key)
}
