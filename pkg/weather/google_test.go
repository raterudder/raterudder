package weather

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/levenlabs/go-llog"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockForecastService struct {
	Service
	CalledForecast bool
	Loc            types.SiteLocation
}

func (m *mockForecastService) Forecast(ctx context.Context, loc types.SiteLocation, startDate, endDate time.Time) ([]types.Weather, error) {
	m.CalledForecast = true
	m.Loc = loc
	return []types.Weather{{Latitude: loc.Latitude, Longitude: loc.Longitude}}, nil
}

func TestGoogleGeocodingWrapper(t *testing.T) {
	t.Run("MissingParams", func(t *testing.T) {
		w := &GoogleGeocodingWrapper{}
		_, err := w.Location(context.Background(), "", "90210")
		assert.ErrorContains(t, err, "country code and zip code are required")

		_, err = w.Location(context.Background(), "US", "")
		assert.ErrorContains(t, err, "country code and zip code are required")
	})

	t.Run("InvalidLocationInputs", func(t *testing.T) {
		var upstreamHits atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			upstreamHits.Add(1)
			rw.WriteHeader(http.StatusOK)
		}))
		defer ts.Close()

		geoURL, err := url.Parse(ts.URL + "/geocode")
		require.NoError(t, err)

		w := &GoogleGeocodingWrapper{
			APIKey:       "FAKE_GMAPS_KEY_MARKER_9911",
			GeocodingURL: geoURL,
			HTTPClient:   ts.Client(),
		}

		_, err = w.Location(context.Background(), "US", strings.Repeat("%", 400000))
		require.ErrorIs(t, err, ErrInvalidLocation)
		assert.NotContains(t, err.Error(), "FAKE_GMAPS_KEY_MARKER_9911")

		_, err = w.Location(context.Background(), "US", strings.Repeat("9", MaxPostalCodeLength+1))
		require.ErrorIs(t, err, ErrInvalidLocation)

		_, err = w.Location(context.Background(), "US", "90210\n")
		require.ErrorIs(t, err, ErrInvalidLocation)

		_, err = w.Location(context.Background(), "U\x00", "90210")
		require.ErrorIs(t, err, ErrInvalidLocation)

		_, err = w.Location(context.Background(), "TOOLONG", "90210")
		require.ErrorIs(t, err, ErrInvalidLocation)

		_, err = w.Location(context.Background(), "US", "%%%")
		require.ErrorIs(t, err, ErrInvalidLocation)

		assert.Equal(t, int32(0), upstreamHits.Load())
	})

	t.Run("GeocodingTransportErrorRedactsAPIKey", func(t *testing.T) {
		closedTS := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {}))
		closedURL := closedTS.URL
		closedClient := closedTS.Client()
		closedTS.Close()

		geoURL, err := url.Parse(closedURL + "/geocode")
		require.NoError(t, err)

		const apiKey = "FAKE_GMAPS_KEY_MARKER_9911+secret/val=1"
		w := &GoogleGeocodingWrapper{
			APIKey:       apiKey,
			GeocodingURL: geoURL,
			HTTPClient:   closedClient,
		}

		_, err = w.Location(context.Background(), "US", "60601")
		require.Error(t, err)
		assert.NotContains(t, err.Error(), "FAKE_GMAPS_KEY_MARKER_9911")
		assert.NotContains(t, err.Error(), apiKey)
		assert.NotContains(t, fmt.Sprintf("%v", llog.ErrKV(err)), "FAKE_GMAPS_KEY_MARKER_9911")
		assert.Contains(t, err.Error(), "key=REDACTED")

		var netErr net.Error
		assert.ErrorAs(t, err, &netErr)
		var urlErr *url.Error
		if assert.ErrorAs(t, err, &urlErr) {
			assert.NotContains(t, urlErr.URL, "FAKE_GMAPS_KEY_MARKER_9911")
			assert.Contains(t, urlErr.URL, "key=REDACTED")
		}
	})

	t.Run("GeocodingAPIError", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			rw.WriteHeader(http.StatusInternalServerError)
		}))
		defer ts.Close()

		geoURL, err := url.Parse(ts.URL + "/geocode")
		require.NoError(t, err)

		w := &GoogleGeocodingWrapper{
			APIKey:       "dummy",
			GeocodingURL: geoURL,
			HTTPClient:   ts.Client(),
		}

		_, err = w.Location(context.Background(), "US", "90210")
		assert.ErrorContains(t, err, "geocoding api returned status 500")
	})

	t.Run("GeocodingZeroResults", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			resp := googleGeocodingResponse{
				Results: nil,
			}
			_ = json.NewEncoder(rw).Encode(resp)
		}))
		defer ts.Close()

		geoURL, err := url.Parse(ts.URL + "/geocode")
		require.NoError(t, err)

		w := &GoogleGeocodingWrapper{
			APIKey:       "dummy",
			GeocodingURL: geoURL,
			HTTPClient:   ts.Client(),
		}

		_, err = w.Location(context.Background(), "US", "90210")
		assert.ErrorContains(t, err, "no location found for zip code 90210 and country code US")
	})

	t.Run("GeocodingStatusNotOK", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			rw.WriteHeader(http.StatusBadRequest)
			_, _ = rw.Write([]byte(`{
				"error": {
					"code": 400,
					"message": "API key not valid. Please pass a valid API key.",
					"status": "INVALID_ARGUMENT"
				}
			}`))
		}))
		defer ts.Close()

		geoURL, err := url.Parse(ts.URL + "/geocode")
		require.NoError(t, err)

		w := &GoogleGeocodingWrapper{
			APIKey:       "dummy",
			GeocodingURL: geoURL,
			HTTPClient:   ts.Client(),
		}

		_, err = w.Location(context.Background(), "US", "90210")
		assert.ErrorContains(t, err, "google geocoding api returned error: API key not valid. Please pass a valid API key. (INVALID_ARGUMENT)")
	})

	t.Run("Success", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/geocode" {
				// Assert query params for v4: address.postalCode, address.regionCode, fields, key
				assert.Equal(t, "90210", r.URL.Query().Get("address.postalCode"))
				assert.Equal(t, "US", r.URL.Query().Get("address.regionCode"))
				assert.Equal(t, "results.location,results.postalAddress", r.URL.Query().Get("fields"))
				assert.Equal(t, "dummy_key", r.URL.Query().Get("key"))

				resp := googleGeocodingResponse{
					Results: []googleGeocodingResult{
						{
							PostalAddress: googleGeocodingPostalAddress{
								Locality: "Beverly Hills",
							},
							Location: googleGeocodingLocation{
								Latitude:  34.0736,
								Longitude: -118.4004,
							},
						},
					},
				}
				_ = json.NewEncoder(rw).Encode(resp)
				return
			}
		}))
		defer ts.Close()

		geoURL, err := url.Parse(ts.URL + "/geocode")
		require.NoError(t, err)

		w := &GoogleGeocodingWrapper{
			APIKey:       "dummy_key",
			GeocodingURL: geoURL,
			HTTPClient:   ts.Client(),
		}

		loc, err := w.Location(context.Background(), "US", "90210")
		require.NoError(t, err)

		assert.Equal(t, "90210", loc.PostalCode)
		assert.Equal(t, "US", loc.CountryCode)
		assert.Equal(t, 34.0736, loc.Latitude)
		assert.Equal(t, -118.4004, loc.Longitude)
		assert.Equal(t, "Beverly Hills", loc.City)
		assert.Equal(t, float64(0), loc.Elevation)
	})

	t.Run("InternationalAlphanumericPostalCode", func(t *testing.T) {
		ts := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/geocode" {
				assert.Equal(t, "SW1A 1AA", r.URL.Query().Get("address.postalCode"))
				assert.Equal(t, "GB", r.URL.Query().Get("address.regionCode"))
				_ = json.NewEncoder(rw).Encode(googleGeocodingResponse{
					Results: []googleGeocodingResult{
						{
							PostalAddress: googleGeocodingPostalAddress{Locality: "London"},
							Location:      googleGeocodingLocation{Latitude: 51.5014, Longitude: -0.1419},
						},
					},
				})
				return
			}
		}))
		defer ts.Close()

		geoURL, err := url.Parse(ts.URL + "/geocode")
		require.NoError(t, err)

		w := &GoogleGeocodingWrapper{
			APIKey:       "FAKE_GMAPS_KEY",
			GeocodingURL: geoURL,
			HTTPClient:   ts.Client(),
		}

		loc, err := w.Location(context.Background(), "GB", "SW1A 1AA")
		require.NoError(t, err)
		assert.Equal(t, "SW1A 1AA", loc.PostalCode)
		assert.Equal(t, "GB", loc.CountryCode)
		assert.Equal(t, "London", loc.City)
	})

	t.Run("ForecastForwarding", func(t *testing.T) {
		mockOM := &mockForecastService{}
		w := &GoogleGeocodingWrapper{
			OpenMeteo: mockOM,
		}

		testLoc := types.SiteLocation{
			Latitude:  34.0736,
			Longitude: -118.4004,
		}
		res, err := w.Forecast(context.Background(), testLoc, time.Now(), time.Now().Add(24*time.Hour))
		require.NoError(t, err)

		assert.True(t, mockOM.CalledForecast)
		if assert.Len(t, res, 1) {
			assert.Equal(t, 34.0736, res[0].Latitude)
			assert.Equal(t, -118.4004, res[0].Longitude)
		}
	})
}
