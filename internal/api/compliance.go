package api

import (
	"net/http"
	"strings"
)

// blockedCountries is a conservative list of jurisdictions where US-style
// sports-betting tooling is most likely to be problematic. We use this only
// for a SOFT warning header (frontend converts it to a banner), not a hard
// block, since the legal landscape varies wildly within the US itself.
var blockedCountries = map[string]bool{
	// Where sports betting is broadly illegal:
	"CN": true, "KP": true, "IR": true, "SY": true, "CU": true,
	// Where this style of consumer betting tool is restricted:
	"AE": true,
}

// GeoBlockMiddleware sets X-Region-Restricted: yes for requests originating
// from a blocked country, based on the geo-IP header that Cloud Run / Cloud
// Load Balancing populates. The frontend reads this on its first JSON call
// and shows a soft warning. We do NOT block requests at this layer to keep
// the public dashboard accessible to operators auditing accuracy.
func GeoBlockMiddleware() func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			cc := strings.ToUpper(r.Header.Get("X-Appengine-Country"))
			if cc == "" {
				cc = strings.ToUpper(r.Header.Get("X-Country-Code"))
			}
			if blockedCountries[cc] {
				w.Header().Set("X-Region-Restricted", "yes")
			}
			next.ServeHTTP(w, r)
		})
	}
}
