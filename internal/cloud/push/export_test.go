package push

import "github.com/hugo-ai/hugo/internal/cloud/app"

// ResolveEnforcerForTest exposes resolveEnforcer to push_test so unit tests can
// verify worker fallback watcher registration without expanding the public API.
func ResolveEnforcerForTest(a *app.App) (EntitlementChecker, app.RoleRunner) {
	return resolveEnforcer(a)
}
