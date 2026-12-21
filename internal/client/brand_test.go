package client

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"
)

type recordingClient struct{ header http.Header }

func (c *recordingClient) Do(req *http.Request) (*http.Response, error) {
	c.header = req.Header.Clone()
	return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
}

func TestDefaultBrandIsSentWithEveryRequest(t *testing.T) {
	t.Setenv(BrandEnv, " dagster.io ")
	recorder := &recordingClient{}
	req, _ := http.NewRequest(http.MethodGet, "https://api.lightsage.com/v2/prompts", nil)

	_, err := WithDefaultBrand(recorder).Do(req)

	require.NoError(t, err)
	require.Equal(t, "dagster.io", recorder.header.Get("X-Lightsage-Brand"))
}

func TestNoBrandLeavesRequestsAlone(t *testing.T) {
	t.Setenv(BrandEnv, "")
	recorder := &recordingClient{}

	require.Same(t, HTTPClient(recorder), WithDefaultBrand(recorder))
}
