package httpapi

import (
	"context"
	"net/http"
)

// machineIDContextKey is the context key for storing the authenticated machine ID.
type machineIDContextKey struct{}
type machineTenantIDContextKey struct{}
type machineUserIDContextKey struct{}

// MachineIDFromContext retrieves the authenticated machine ID from the request context.
func MachineIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(machineIDContextKey{}).(string)
	return v
}

// MachineTenantIDFromContext retrieves the authenticated tenant ID from the request context.
func MachineTenantIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(machineTenantIDContextKey{}).(string)
	return v
}

// MachineUserIDFromContext retrieves the authenticated user ID from the request context.
func MachineUserIDFromContext(ctx context.Context) string {
	v, _ := ctx.Value(machineUserIDContextKey{}).(string)
	return v
}

// requireMachineAuth wraps a handler with machine token authentication.
// It authenticates the machine using the identity service and stores the machine ID,
// user ID, and tenant ID in the request context for downstream handlers.
func requireMachineAuth(identity veMachineAuthenticator) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			principal, ok := authenticateVEMachine(w, r, identity)
			if !ok {
				return
			}
			ctx := context.WithValue(r.Context(), machineIDContextKey{}, principal.MachineID)
			ctx = context.WithValue(ctx, machineTenantIDContextKey{}, principal.TenantID)
			ctx = context.WithValue(ctx, machineUserIDContextKey{}, principal.UserID)
			next(w, r.WithContext(ctx))
		}
	}
}
