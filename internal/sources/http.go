package sources

import (
	"fmt"
	"net/http"
	"strings"
)

// NoDowngradeCheckRedirect restricts HTTP redirects to http/https schemes,
// prevents HTTPS-to-HTTP protocol downgrades, and caps redirect hops at 10.
func NoDowngradeCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return fmt.Errorf("stopped after 10 redirects")
	}
	scheme := strings.ToLower(req.URL.Scheme)
	if scheme != "http" && scheme != "https" {
		return fmt.Errorf("refusing redirect to unsupported scheme %q", req.URL.Scheme)
	}
	for _, prev := range via {
		if strings.EqualFold(prev.URL.Scheme, "https") && !strings.EqualFold(req.URL.Scheme, "https") {
			return fmt.Errorf("refusing redirect downgrade from https to %q", req.URL.Scheme)
		}
	}
	return nil
}
