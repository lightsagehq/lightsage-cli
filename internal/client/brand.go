package client

import (
	"net/http"
	"os"
	"strings"
)

// BrandEnv names the brand every command uses when it is set: one of the
// organization's brands, by domain, ID or exact name. A command's --brand
// flag wins over it.
const BrandEnv = "LIGHTSAGE_BRAND"

const brandHeader = "X-Lightsage-Brand"

type brandClient struct {
	next  HTTPClient
	brand string
}

func (c brandClient) Do(req *http.Request) (*http.Response, error) {
	if req.Header.Get(brandHeader) == "" {
		req.Header.Set(brandHeader, c.brand)
	}
	return c.next.Do(req)
}

// WithDefaultBrand sends LIGHTSAGE_BRAND with every request, so an
// organization with several brands can pick one for a whole shell session.
func WithDefaultBrand(client HTTPClient) HTTPClient {
	brand := strings.TrimSpace(os.Getenv(BrandEnv))
	if brand == "" {
		return client
	}
	return brandClient{next: client, brand: brand}
}
