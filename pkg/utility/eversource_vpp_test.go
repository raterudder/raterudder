package utility

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/storage/storagemock"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

type countingReader struct {
	r     io.Reader
	bytes int64
}

func (cr *countingReader) Read(p []byte) (int, error) {
	n, err := cr.r.Read(p)
	cr.bytes += int64(n)
	return n, err
}

func TestParseVPPHistory(t *testing.T) {
	t.Run("Parse valid VPP history HTML", func(t *testing.T) {
		sampleHTML := `
<html>
<body>
<table class="table">
<thead>
<tr>
  <th>Date</th>
  <th colspan="2">Last Resort Service</th>
  <th colspan="2">Residential</th>
</tr>
<tr>
  <td>&nbsp;</td>
  <td>On-Peak</td>
  <td>Off-Peak</td>
  <td>On-Peak</td>
  <td>Off-Peak</td>
</tr>
</thead>
<tbody>
<tr>
  <td>06/30/2026</td>
  <td>0.09301</td>
  <td>0.08860</td>
  <td>0.12700</td>
  <td>0.08330</td>
</tr>
<tr>
  <td>06/29/2026</td>
  <td>0.08540</td>
  <td>0.08860</td>
  <td>0.12040</td>
  <td>0.08330</td>
</tr>
</tbody>
</table>
</body>
</html>`

		rates, unavailableDates, err := parseVPPHistory(context.Background(), strings.NewReader(sampleHTML), time.Time{}, time.Time{})
		require.NoError(t, err)
		assert.Empty(t, unavailableDates)
		if assert.Len(t, rates, 2) {
			assert.Equal(t, time.Date(2026, time.June, 30, 0, 0, 0, 0, etLocation), rates[0].date)
			assert.InDelta(t, 0.12700, rates[0].onPeakPrice, 1e-6)
			assert.InDelta(t, 0.08330, rates[0].offPeakPrice, 1e-6)

			assert.Equal(t, time.Date(2026, time.June, 29, 0, 0, 0, 0, etLocation), rates[1].date)
			assert.InDelta(t, 0.12040, rates[1].onPeakPrice, 1e-6)
			assert.InDelta(t, 0.08330, rates[1].offPeakPrice, 1e-6)
		}
	})

	t.Run("Short-circuits and filters by date range", func(t *testing.T) {
		sampleHTML := `
<html>
<body>
<table class="table">
<thead>
<tr>
  <th>Date</th>
  <th colspan="2">Residential</th>
</tr>
<tr>
  <td>&nbsp;</td>
  <td>On-Peak</td>
  <td>Off-Peak</td>
</tr>
</thead>
<tbody>
<tr>
  <td>06/30/2026</td>
  <td>0.12700</td>
  <td>0.08330</td>
</tr>
<tr>
  <td>06/29/2026</td>
  <td>0.12040</td>
  <td>0.08330</td>
</tr>
<tr>
  <td>06/28/2026</td>
  <td>0.11000</td>
  <td>0.08000</td>
</tr>
</tbody>
</table>
</body>
</html>`

		// Filter for June 29 only (targetStart = 06/29/2026, targetEnd = 06/29/2026 23:59:59)
		start := time.Date(2026, time.June, 29, 0, 0, 0, 0, etLocation)
		end := time.Date(2026, time.June, 29, 23, 59, 59, 0, etLocation)
		rates, _, err := parseVPPHistory(context.Background(), strings.NewReader(sampleHTML), start, end)
		require.NoError(t, err)
		if assert.Len(t, rates, 1) {
			assert.Equal(t, start, rates[0].date)
			assert.InDelta(t, 0.12040, rates[0].onPeakPrice, 1e-6)
		}
	})

	t.Run("Returns nil when Residential header is missing", func(t *testing.T) {
		missingResHTML := `
<html>
<body>
<table class="table">
<thead>
<tr>
  <th>Date</th>
  <th colspan="2">Last Resort Service</th>
</tr>
<tr>
  <td>&nbsp;</td>
  <td>On-Peak</td>
  <td>Off-Peak</td>
</tr>
</thead>
<tbody>
<tr>
  <td>06/30/2026</td>
  <td>0.09301</td>
  <td>0.08860</td>
</tr>
</tbody>
</table>
</body>
</html>`

		rates, _, err := parseVPPHistory(context.Background(), strings.NewReader(missingResHTML), time.Time{}, time.Time{})
		require.NoError(t, err)
		assert.Nil(t, rates)
	})

	t.Run("Returns nil when On-Peak or Off-Peak sub-header is missing", func(t *testing.T) {
		missingSubPeakHTML := `
<html>
<body>
<table class="table">
<thead>
<tr>
  <th>Date</th>
  <th colspan="2">Residential</th>
</tr>
<tr>
  <td>&nbsp;</td>
  <td>Mid-Peak</td>
  <td>Off-Peak</td>
</tr>
</thead>
<tbody>
<tr>
  <td>06/30/2026</td>
  <td>0.12700</td>
  <td>0.08330</td>
</tr>
</tbody>
</table>
</body>
</html>`

		rates, _, err := parseVPPHistory(context.Background(), strings.NewReader(missingSubPeakHTML), time.Time{}, time.Time{})
		require.NoError(t, err)
		assert.Nil(t, rates)
	})

	t.Run("Skips non-overlapping month tables and streams multi-megabyte HTML", func(t *testing.T) {
		var sb strings.Builder
		sb.Grow(2_200_000)
		sb.WriteString(`<html><body><table><tr><td>`)

		for month := time.January; month <= time.December; month++ {
			sb.WriteString(`<table class="table"><thead><tr><th>Date</th><th colspan="2">Last Resort Service</th><th colspan="2">Residential</th></tr>`)
			sb.WriteString(`<tr><td>&nbsp;</td><td>On-Peak</td><td>Off-Peak</td><td>On-Peak</td><td>Off-Peak</td></tr></thead><tbody>`)
			// Write ~1,800 historical rows per month table (~2.1 MB total across 12 tables)
			for i := 0; i < 1800; i++ {
				year := 2026 - (i / 20)
				day := (i % 20) + 1
				fmt.Fprintf(&sb, "<tr><td>%02d/%02d/%04d</td><td>0.09301</td><td>0.08860</td><td>0.15000</td><td>0.08330</td></tr>\n", int(month), day, year)
			}
			sb.WriteString(`</tbody></table>`)
		}
		sb.WriteString(`</td></tr></table></body></html>`)
		largeHTML := sb.String()
		require.Greater(t, len(largeHTML), 2_000_000)

		start := time.Date(2026, time.June, 18, 0, 0, 0, 0, etLocation)
		end := time.Date(2026, time.June, 20, 0, 0, 0, 0, etLocation)

		runtime.GC()
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)

		rates, _, err := parseVPPHistory(context.Background(), strings.NewReader(largeHTML), start, end)
		require.NoError(t, err)

		runtime.ReadMemStats(&after)
		allocBytes := after.TotalAlloc - before.TotalAlloc
		// Streaming tokenizer skipping 11 non-overlapping months stays far below html.Parse (~16.24 MiB),
		// including when Go's -race detector allocates a 4 MiB instrumentation slab.
		assert.Less(t, allocBytes, uint64(6*1024*1024))

		if assert.Len(t, rates, 3) {
			assert.Equal(t, time.Date(2026, time.June, 18, 0, 0, 0, 0, etLocation), rates[0].date)
			assert.Equal(t, time.Date(2026, time.June, 19, 0, 0, 0, 0, etLocation), rates[1].date)
			assert.Equal(t, time.Date(2026, time.June, 20, 0, 0, 0, 0, etLocation), rates[2].date)
		}
	})

	t.Run("Logs warnings on malformed cells and preserves explicit weekend rows", func(t *testing.T) {
		mixedHTML := `
<html>
<body>
<table class="table">
<thead>
<tr>
  <th>Date</th>
  <th colspan="2">Residential</th>
</tr>
<tr>
  <td>&nbsp;</td>
  <td>On-Peak</td>
  <td>Off-Peak</td>
</tr>
</thead>
<tbody>
<tr>
  <td>not-a-date</td>
  <td>0.15000</td>
  <td>0.08000</td>
</tr>
<tr>
  <td>06/29/2026</td>
  <td>0.14500</td>
</tr>
<tr>
  <td>06/28/2026</td>
  <td>N/A</td>
  <td>0.08000</td>
</tr>
<tr>
  <td>06/27/2026</td>
  <td>0.09123</td>
  <td>0.09123</td>
</tr>
<tr>
  <td>06/26/2026</td>
  <td>0.15000</td>
  <td>0.08000</td>
</tr>
</tbody>
</table>
</body>
</html>`

		rates, _, err := parseVPPHistory(context.Background(), strings.NewReader(mixedHTML), time.Time{}, time.Time{})
		require.NoError(t, err)
		if assert.Len(t, rates, 2) {
			assert.Equal(t, time.Date(2026, time.June, 27, 0, 0, 0, 0, etLocation), rates[0].date)
			assert.InDelta(t, 0.09123, rates[0].offPeakPrice, 1e-6)
			assert.Equal(t, time.Date(2026, time.June, 26, 0, 0, 0, 0, etLocation), rates[1].date)
			assert.InDelta(t, 0.15000, rates[1].onPeakPrice, 1e-6)
			assert.InDelta(t, 0.08000, rates[1].offPeakPrice, 1e-6)
		}
	})

	t.Run("Stops reading once target month tables close and skips years before targetStart", func(t *testing.T) {
		var sb strings.Builder
		sb.Grow(1_600_000)
		sb.WriteString(`<html><body>`)

		// Target range spans May 31, 2026 to June 2, 2026 (target months: May and June).
		for _, month := range []time.Month{time.May, time.June, time.July, time.August} {
			sb.WriteString(`<table class="table"><thead><tr><th>Date</th><th colspan="2">Residential</th></tr>`)
			sb.WriteString(`<tr><td>&nbsp;</td><td>On-Peak</td><td>Off-Peak</td></tr></thead><tbody>`)
			// 2026 rows
			for day := 28; day <= 31; day++ {
				if month == time.June && day > 30 {
					continue
				}
				fmt.Fprintf(&sb, "<tr><td>%02d/%02d/2026</td><td>0.15000</td><td>0.08000</td></tr>\n", int(month), day)
			}
			for day := 1; day <= 3; day++ {
				fmt.Fprintf(&sb, "<tr><td>%02d/%02d/2026</td><td>0.15500</td><td>0.08200</td></tr>\n", int(month), day)
			}
			// Older years (2025 down to 2005) — should trigger table skip in May & June.
			for year := 2025; year >= 2005; year-- {
				for day := 1; day <= 20; day++ {
					fmt.Fprintf(&sb, "<tr><td>%02d/%02d/%04d</td><td>0.14000</td><td>0.07500</td></tr>\n", int(month), day, year)
				}
			}
			sb.WriteString(`</tbody></table>`)
		}

		// Append 1 MiB trailing __VIEWSTATE after July/August tables; parser must stop as soon as June closes.
		sb.WriteString(`<input type="hidden" name="__VIEWSTATE" value="`)
		sb.WriteString(strings.Repeat("A", 1_048_576))
		sb.WriteString(`" /></body></html>`)
		htmlPayload := sb.String()

		cr := &countingReader{r: strings.NewReader(htmlPayload)}
		start := time.Date(2026, time.May, 31, 0, 0, 0, 0, etLocation)
		end := time.Date(2026, time.June, 2, 0, 0, 0, 0, etLocation)

		rates, _, err := parseVPPHistory(context.Background(), cr, start, end)
		require.NoError(t, err)
		if assert.Len(t, rates, 3) {
			assert.Equal(t, time.Date(2026, time.May, 31, 0, 0, 0, 0, etLocation), rates[0].date)
			assert.Equal(t, time.Date(2026, time.June, 1, 0, 0, 0, 0, etLocation), rates[1].date)
			assert.Equal(t, time.Date(2026, time.June, 2, 0, 0, 0, 0, etLocation), rates[2].date)
		}
		// Must stop well before reading the 1 MiB trailing __VIEWSTATE and July/August tables.
		assert.Less(t, cr.bytes, int64(len(htmlPayload)-1_000_000))
	})

	t.Run("Rejects empty or whitespace-only responses", func(t *testing.T) {
		ratesEmpty, unavailableEmpty, errEmpty := parseVPPHistory(context.Background(), strings.NewReader(""), time.Time{}, time.Time{})
		assert.ErrorContains(t, errEmpty, "empty")
		assert.Nil(t, ratesEmpty)
		assert.Nil(t, unavailableEmpty)

		ratesWS, unavailableWS, errWS := parseVPPHistory(context.Background(), strings.NewReader("   \n\t  "), time.Time{}, time.Time{})
		assert.ErrorContains(t, errWS, "empty")
		assert.Nil(t, ratesWS)
		assert.Nil(t, unavailableWS)
	})

	t.Run("Skips unavailable cells and tracks unavailable dates", func(t *testing.T) {
		unavailableHTML := `
<html><body><table class="table">
<thead>
<tr><th>Date</th><th colspan="2">Residential</th></tr>
<tr><td>&nbsp;</td><td>On-Peak</td><td>Off-Peak</td></tr>
</thead>
<tbody>
<tr><td>11/27/2026</td><td>unavailable</td><td>unavailable</td></tr>
<tr><td>11/26/2026</td><td>Unavailable</td><td>0.08330</td></tr>
<tr><td>11/25/2026</td><td>0.15100</td><td>0.08330</td></tr>
</tbody>
</table></body></html>`

		start := time.Date(2026, time.November, 24, 0, 0, 0, 0, etLocation)
		end := time.Date(2026, time.November, 28, 0, 0, 0, 0, etLocation)
		rates, unavailableDates, err := parseVPPHistory(context.Background(), strings.NewReader(unavailableHTML), start, end)
		require.NoError(t, err)
		if assert.Len(t, rates, 1) {
			assert.Equal(t, time.Date(2026, time.November, 25, 0, 0, 0, 0, etLocation), rates[0].date)
		}
		assert.True(t, unavailableDates["2026-11-27"])
		assert.True(t, unavailableDates["2026-11-26"])
	})
}

func TestBaseEversourceVPP(t *testing.T) {
	sampleHTML := `
<html>
<body>
<table class="table">
<thead>
<tr>
  <th>Date</th>
  <th colspan="2">Last Resort Service</th>
  <th colspan="2">Residential</th>
</tr>
<tr>
  <td>&nbsp;</td>
  <td>On-Peak</td>
  <td>Off-Peak</td>
  <td>On-Peak</td>
  <td>Off-Peak</td>
</tr>
</thead>
<tbody>
<tr>
  <td>06/30/2026</td>
  <td>0.09301</td>
  <td>0.08860</td>
  <td>0.15000</td>
  <td>0.08000</td>
</tr>
<tr>
  <td>07/01/2026</td>
  <td>0.09500</td>
  <td>0.08900</td>
  <td>0.16000</td>
  <td>0.08500</td>
</tr>
</tbody>
</table>
</body>
</html>`

	base := &baseEversourceVPP{
		vppHistoryURL: "",
		client:        common.HTTPClient(10 * time.Second),
		cachedPrices:  make(map[string][]types.Price),
	}

	// Pre-populate parsed rates in memory cache for test date
	rates, _, err := parseVPPHistory(context.Background(), strings.NewReader(sampleHTML), time.Time{}, time.Time{})
	require.NoError(t, err)
	for _, r := range rates {
		dateStr := r.date.Format("2006-01-02")
		base.cachedPrices[dateStr] = dailyRateToHourlyPrices(r)
	}

	t.Run("Hourly prices for weekday contain on-peak and off-peak periods", func(t *testing.T) {
		date := time.Date(2026, time.June, 30, 0, 0, 0, 0, etLocation) // Tuesday
		prices, err := base.getPricesForDate(context.Background(), date)
		require.NoError(t, err)
		if assert.Len(t, prices, 24) {
			// Hour 14 (2 PM) is On-Peak (12-20)
			assert.InDelta(t, 0.15000, prices[14].DollarsPerKWH, 1e-6)
			assert.Equal(t, "Eversource CT VPP On-Peak", prices[14].PeriodName)

			// Hour 8 (8 AM) is Off-Peak
			assert.InDelta(t, 0.08000, prices[8].DollarsPerKWH, 1e-6)
			assert.Equal(t, "Eversource CT VPP Off-Peak", prices[8].PeriodName)
		}
	})

	t.Run("SiteFees applies delivery fee and generation adjustment to eversource_ct_vpp", func(t *testing.T) {
		siteFees := &SiteFees{
			base:   base,
			siteID: "test-site",
		}
		err := siteFees.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "eversource",
			UtilityRate:     "eversource_ct_vpp",
		})
		require.NoError(t, err)

		// Check June 30, 2026 On-Peak (Delivery 0.12228 - FMCC 0.00150 = 0.12078)
		start := time.Date(2026, time.June, 30, 14, 0, 0, 0, etLocation)
		end := time.Date(2026, time.June, 30, 15, 0, 0, 0, etLocation)
		prices, err := siteFees.GetConfirmedPrices(context.Background(), start, end)
		require.NoError(t, err)
		if assert.Len(t, prices, 1) {
			// Base supply (0.15000) + Delivery&FMCC (0.12078) = 0.27078
			assert.InDelta(t, 0.27078, prices[0].DollarsPerKWH, 1e-6)
			assert.InDelta(t, -0.0402, prices[0].GenerationAdjustmentDollarsPerKWH, 1e-6)
		}

		// Check July 1, 2026 On-Peak (Delivery 0.15853 - FMCC 0.00210 = 0.15643)
		startJulOn := time.Date(2026, time.July, 1, 14, 0, 0, 0, etLocation)
		endJulOn := time.Date(2026, time.July, 1, 15, 0, 0, 0, etLocation)
		pricesJulOn, err := siteFees.GetConfirmedPrices(context.Background(), startJulOn, endJulOn)
		require.NoError(t, err)
		if assert.Len(t, pricesJulOn, 1) {
			// Base supply (0.16000) + On-Peak Delivery&FMCC (0.15643) = 0.31643
			assert.InDelta(t, 0.31643, pricesJulOn[0].DollarsPerKWH, 1e-6)
			assert.InDelta(t, -0.0402, pricesJulOn[0].GenerationAdjustmentDollarsPerKWH, 1e-6)
			assert.Equal(t, "On-Peak", pricesJulOn[0].PeriodName)
		}

		// Check July 1, 2026 Off-Peak (Delivery 0.10125 - FMCC 0.00210 = 0.09915)
		startJulOff := time.Date(2026, time.July, 1, 8, 0, 0, 0, etLocation)
		endJulOff := time.Date(2026, time.July, 1, 9, 0, 0, 0, etLocation)
		pricesJulOff, err := siteFees.GetConfirmedPrices(context.Background(), startJulOff, endJulOff)
		require.NoError(t, err)
		if assert.Len(t, pricesJulOff, 1) {
			// Base supply (0.08500) + Off-Peak Delivery&FMCC (0.09915) = 0.18415
			assert.InDelta(t, 0.18415, pricesJulOff[0].DollarsPerKWH, 1e-6)
			assert.InDelta(t, -0.0402, pricesJulOff[0].GenerationAdjustmentDollarsPerKWH, 1e-6)
			assert.Equal(t, "Off-Peak", pricesJulOff[0].PeriodName)
		}

		// Verify SiteFees.GetPeriods exposes named On-Peak and Off-Peak TOU periods
		periods, err := siteFees.GetPeriods(context.Background())
		require.NoError(t, err)
		periodNames := make(map[string]bool)
		for _, p := range periods {
			periodNames[p.Name] = true
		}
		assert.True(t, periodNames["On-Peak"])
		assert.True(t, periodNames["Off-Peak"])

		// Check with 2025 application year (adjustment -$0.0050/kWh)
		siteFees2025 := &SiteFees{
			base:   base,
			siteID: "test-site",
		}
		err = siteFees2025.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "eversource",
			UtilityRate:     "eversource_ct_vpp",
			UtilityRateOptions: types.UtilityRateOptions{
				NetMeteringScheme: "2025",
			},
		})
		require.NoError(t, err)
		prices2025, err := siteFees2025.GetConfirmedPrices(context.Background(), start, end)
		require.NoError(t, err)
		if assert.Len(t, prices2025, 1) {
			assert.InDelta(t, 0.27078, prices2025[0].DollarsPerKWH, 1e-6)
			assert.InDelta(t, -0.0050, prices2025[0].GenerationAdjustmentDollarsPerKWH, 1e-6)
		}
	})

	t.Run("Memory Cache hit avoids DB query and HTTP fetch", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		c := &baseEversourceVPP{
			vppHistoryURL: "http://invalid-url-should-not-be-called",
			client:        common.HTTPClient(time.Second),
			cachedPrices:  make(map[string][]types.Price),
			db:            m,
		}

		testDate := time.Date(2026, time.June, 30, 0, 0, 0, 0, etLocation)
		dateStr := testDate.Format("2006-01-02")
		c.cachedPrices[dateStr] = []types.Price{
			{
				TSStart:       time.Date(2026, time.June, 30, 12, 0, 0, 0, etLocation),
				TSEnd:         time.Date(2026, time.June, 30, 13, 0, 0, 0, etLocation),
				DollarsPerKWH: 0.15,
				PeriodName:    "Eversource CT VPP On-Peak",
			},
		}

		start := time.Date(2026, time.June, 30, 12, 0, 0, 0, etLocation)
		end := time.Date(2026, time.June, 30, 13, 0, 0, 0, etLocation)
		prices, err := c.GetConfirmedPrices(context.Background(), start, end)
		require.NoError(t, err)
		if assert.Len(t, prices, 1) {
			assert.InDelta(t, 0.15, prices[0].DollarsPerKWH, 1e-6)
		}
		m.AssertExpectations(t)
	})

	t.Run("Memory Cache miss falls back to DB if complete", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		c := &baseEversourceVPP{
			vppHistoryURL: "http://invalid-url-should-not-be-called",
			client:        common.HTTPClient(time.Second),
			cachedPrices:  make(map[string][]types.Price),
			db:            m,
		}

		start := time.Date(2026, time.June, 30, 12, 0, 0, 0, etLocation)
		end := time.Date(2026, time.June, 30, 13, 0, 0, 0, etLocation)
		dayStart := time.Date(2026, time.June, 30, 0, 0, 0, 0, etLocation)
		dayEnd := time.Date(2026, time.July, 1, 0, 0, 0, 0, etLocation)

		dbState := []types.PriceState{
			{
				Price: types.Price{
					TSStart:       start,
					TSEnd:         end,
					DollarsPerKWH: 0.15,
					PeriodName:    "Eversource CT VPP On-Peak",
				},
				Confirmed: true,
			},
		}

		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", dayStart, dayEnd).Return(dbState, nil).Once()

		prices, err := c.GetConfirmedPrices(context.Background(), start, end)
		require.NoError(t, err)
		if assert.Len(t, prices, 1) {
			assert.InDelta(t, 0.15, prices[0].DollarsPerKWH, 1e-6)
		}
		// Verify cached in memory
		assert.Len(t, c.cachedPrices["2026-06-30"], 1)
		m.AssertExpectations(t)
	})

	t.Run("Memory Cache miss and DB miss falls back to HTTP and limits upserts", func(t *testing.T) {
		now := time.Now().In(etLocation)
		todayStr := now.Format("01/02/2006")
		dynamicHTML := fmt.Sprintf(`
<html>
<body>
<table class="table">
<thead>
<tr>
  <th>Date</th>
  <th colspan="2">Last Resort Service</th>
  <th colspan="2">Residential</th>
</tr>
<tr>
  <td>&nbsp;</td>
  <td>On-Peak</td>
  <td>Off-Peak</td>
  <td>On-Peak</td>
  <td>Off-Peak</td>
</tr>
</thead>
<tbody>
<tr>
  <td>%s</td>
  <td>0.09301</td>
  <td>0.08860</td>
  <td>0.15000</td>
  <td>0.08000</td>
</tr>
</tbody>
</table>
</body>
</html>`, todayStr)

		httpCalled := false
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalled = true
			_, _ = w.Write([]byte(dynamicHTML))
		}))
		defer ts.Close()

		m := &storagemock.MockDatabase{}
		c := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        ts.Client(),
			cachedPrices:  make(map[string][]types.Price),
			db:            m,
		}

		start := time.Date(now.Year(), now.Month(), now.Day(), 12, 0, 0, 0, etLocation)
		end := time.Date(now.Year(), now.Month(), now.Day(), 13, 0, 0, 0, etLocation)
		dayStart := truncateDay(now)
		dayEnd := dayStart.AddDate(0, 0, 1)

		// 1. Initial range lookup in DB returns empty (DB miss)
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", dayStart, dayEnd).Return([]types.PriceState{}, nil).Once()

		// 2. Lookup for recent history in fetchHistoryAndCache returns existing DB prices (so past 30 days are ignored)
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", mock.Anything, mock.Anything).Return([]types.PriceState{
			{Confirmed: true},
		}, nil).Once()

		// 3. Upsert is called with filtered recent prices (NOT all 30 days / 720 items)
		m.On("UpsertUtilityPrices", mock.Anything, "eversource_ct_vpp", mock.MatchedBy(func(toUpsert []types.PriceState) bool {
			// Must upsert recent prices only (e.g. <= 96 items for 3-4 days, not full 720)
			return len(toUpsert) > 0 && len(toUpsert) <= 96
		}), 0).Return(nil).Once()

		prices, err := c.GetConfirmedPrices(context.Background(), start, end)
		require.NoError(t, err)
		assert.True(t, httpCalled, "HTTP server should be called on DB miss")
		expectedPrice := 0.08
		if now.Weekday() >= time.Monday && now.Weekday() <= time.Friday {
			expectedPrice = 0.15
		}
		if assert.Len(t, prices, 1) {
			assert.InDelta(t, expectedPrice, prices[0].DollarsPerKWH, 1e-6)
		}
		m.AssertExpectations(t)
	})

	t.Run("Synthesizes weekend Off-Peak prices across GetCurrentPrice GetFuturePrices and GetConfirmedPrices", func(t *testing.T) {
		// Real vpphistory.aspx omits Saturday (06/27/2026) and Sunday (06/28/2026) rows
		weekdayOnlyHTML := `
<html>
<body>
<table class="table">
<thead>
<tr>
  <th>Date</th>
  <th colspan="2">Last Resort Service</th>
  <th colspan="2">Residential</th>
</tr>
<tr>
  <td>&nbsp;</td>
  <td>On-Peak</td>
  <td>Off-Peak</td>
  <td>On-Peak</td>
  <td>Off-Peak</td>
</tr>
</thead>
<tbody>
<tr>
  <td>06/29/2026</td>
  <td>0.09100</td>
  <td>0.08860</td>
  <td>0.14500</td>
  <td>0.08330</td>
</tr>
<tr>
  <td>06/26/2026</td>
  <td>0.09301</td>
  <td>0.08860</td>
  <td>0.15000</td>
  <td>0.08330</td>
</tr>
</tbody>
</table>
</body>
</html>`

		var httpCalls atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			_, _ = w.Write([]byte(weekdayOnlyHTML))
		}))
		defer ts.Close()

		satAfternoon := time.Date(2026, time.June, 27, 14, 30, 0, 0, etLocation) // Saturday 2:30 PM ET
		currentNow := satAfternoon

		m := &storagemock.MockDatabase{}
		c := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        ts.Client(),
			cachedPrices:  make(map[string][]types.Price),
			db:            m,
			nowFunc:       func() time.Time { return currentNow },
		}

		satStart := time.Date(2026, time.June, 27, 0, 0, 0, 0, etLocation)
		sunStart := time.Date(2026, time.June, 28, 0, 0, 0, 0, etLocation)
		monStart := time.Date(2026, time.June, 29, 0, 0, 0, 0, etLocation)
		tueStart := time.Date(2026, time.June, 30, 0, 0, 0, 0, etLocation)

		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", satStart, sunStart).Return([]types.PriceState{}, nil).Once()
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", satStart.AddDate(0, 0, -3), tueStart).Return([]types.PriceState{{Confirmed: true}}, nil).Once()
		m.On("UpsertUtilityPrices", mock.Anything, "eversource_ct_vpp", mock.Anything, 0).Return(nil).Once()

		// 1. Saturday GetCurrentPrice during weekday peak window (14:30 ET) returns synthesized Off-Peak rate
		curPrice, err := c.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.InDelta(t, 0.08330, curPrice.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Eversource CT VPP Off-Peak", curPrice.PeriodName)
		assert.Equal(t, int32(1), httpCalls.Load())

		// 2. Saturday GetFuturePrices covers rest of Saturday (14:00..24:00 = 10h) + all 24h of Sunday = 34h from cache
		satFuture, err := c.GetFuturePrices(context.Background())
		require.NoError(t, err)
		if assert.Len(t, satFuture, 34) {
			for _, p := range satFuture {
				assert.InDelta(t, 0.08330, p.DollarsPerKWH, 1e-6)
				assert.Equal(t, "Eversource CT VPP Off-Peak", p.PeriodName)
			}
		}
		assert.Equal(t, int32(1), httpCalls.Load())

		// 3. GetConfirmedPrices across full weekend [Saturday 00:00, Monday 00:00) hits cache with 48 Off-Peak hours
		weekendConfirmed, err := c.GetConfirmedPrices(context.Background(), satStart, monStart)
		require.NoError(t, err)
		if assert.Len(t, weekendConfirmed, 48) {
			assert.Equal(t, satStart, weekendConfirmed[0].TSStart)
			assert.Equal(t, monStart, weekendConfirmed[47].TSEnd)
		}
		assert.Equal(t, int32(1), httpCalls.Load())

		// 4. Advance clock to Sunday 15:00 ET: GetCurrentPrice and GetFuturePrices (Sun + Mon) hit cache
		currentNow = time.Date(2026, time.June, 28, 15, 0, 0, 0, etLocation)
		sunCurPrice, err := c.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.InDelta(t, 0.08330, sunCurPrice.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Eversource CT VPP Off-Peak", sunCurPrice.PeriodName)

		sunFuture, err := c.GetFuturePrices(context.Background())
		require.NoError(t, err)
		// Sunday 14:00-15:00 (TSEnd == 15:00) + 15:00..24:00 (9h) + Monday 24h = 34h
		assert.Len(t, sunFuture, 34)
		assert.Equal(t, int32(1), httpCalls.Load())

		// 5. Verify SiteFees wraps synthesized weekend prices cleanly
		siteFees := &SiteFees{base: c, siteID: "test-site"}
		require.NoError(t, siteFees.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "eversource",
			UtilityRate:     "eversource_ct_vpp",
		}))
		siteCurPrice, err := siteFees.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		// June 2026 Off-Peak supply (0.08330) + Delivery&FMCC (0.12078) = 0.20408
		assert.InDelta(t, 0.20408, siteCurPrice.DollarsPerKWH, 1e-6)

		m.AssertExpectations(t)
	})

	t.Run("Weekend synthesis prefers same half-year weekday and falls back across half-year boundary", func(t *testing.T) {
		// Case 1: July 1, 2028 is Saturday; both Friday 06/30/2028 (H1: 0.08000) and Monday 07/03/2028 (H2: 0.09500) exist.
		// Saturday 07/01/2028 is 1 day from Friday (H1) and 2 days from Monday (H2), so same-half-year rule picks Monday (0.09500).
		bothHalvesRates := []vppDailyRate{
			{date: time.Date(2028, time.June, 30, 0, 0, 0, 0, etLocation), onPeakPrice: 0.15000, offPeakPrice: 0.08000},
			{date: time.Date(2028, time.July, 3, 0, 0, 0, 0, etLocation), onPeakPrice: 0.16500, offPeakPrice: 0.09500},
		}
		filledBoth := fillEversourceVPPWeekendRates(
			bothHalvesRates,
			time.Date(2028, time.June, 30, 0, 0, 0, 0, etLocation),
			time.Date(2028, time.July, 3, 0, 0, 0, 0, etLocation),
		)
		byDateBoth := make(map[string]vppDailyRate)
		for _, r := range filledBoth {
			byDateBoth[r.date.Format("2006-01-02")] = r
		}
		if assert.Contains(t, byDateBoth, "2028-07-01") && assert.Contains(t, byDateBoth, "2028-07-02") {
			assert.InDelta(t, 0.09500, byDateBoth["2028-07-01"].offPeakPrice, 1e-6)
			assert.InDelta(t, 0.09500, byDateBoth["2028-07-02"].offPeakPrice, 1e-6)
		}

		// Case 2: January 1, 2028 is Saturday before Monday 01/03/2028 is published; falls back to Friday 12/31/2027.
		beforeMondayRates := []vppDailyRate{
			{date: time.Date(2027, time.December, 31, 0, 0, 0, 0, etLocation), onPeakPrice: 0.14000, offPeakPrice: 0.07900},
		}
		filledFallback := fillEversourceVPPWeekendRates(
			beforeMondayRates,
			time.Date(2027, time.December, 31, 0, 0, 0, 0, etLocation),
			time.Date(2028, time.January, 2, 0, 0, 0, 0, etLocation),
		)
		byDateFallback := make(map[string]vppDailyRate)
		for _, r := range filledFallback {
			byDateFallback[r.date.Format("2006-01-02")] = r
		}
		if assert.Contains(t, byDateFallback, "2028-01-01") && assert.Contains(t, byDateFallback, "2028-01-02") {
			assert.InDelta(t, 0.07900, byDateFallback["2028-01-01"].offPeakPrice, 1e-6)
			assert.InDelta(t, 0.07900, byDateFallback["2028-01-02"].offPeakPrice, 1e-6)
		}

		// Case 3: Explicit Saturday row in HTML is preserved while missing Sunday is synthesized.
		explicitSatRates := []vppDailyRate{
			{date: time.Date(2026, time.June, 26, 0, 0, 0, 0, etLocation), onPeakPrice: 0.15000, offPeakPrice: 0.08000},
			{date: time.Date(2026, time.June, 27, 0, 0, 0, 0, etLocation), onPeakPrice: 0.09123, offPeakPrice: 0.09123},
		}
		filledExplicit := fillEversourceVPPWeekendRates(
			explicitSatRates,
			time.Date(2026, time.June, 26, 0, 0, 0, 0, etLocation),
			time.Date(2026, time.June, 28, 0, 0, 0, 0, etLocation),
		)
		byDateExplicit := make(map[string]vppDailyRate)
		for _, r := range filledExplicit {
			byDateExplicit[r.date.Format("2006-01-02")] = r
		}
		if assert.Contains(t, byDateExplicit, "2026-06-27") && assert.Contains(t, byDateExplicit, "2026-06-28") {
			assert.InDelta(t, 0.09123, byDateExplicit["2026-06-27"].offPeakPrice, 1e-6)
			assert.InDelta(t, 0.08000, byDateExplicit["2026-06-28"].offPeakPrice, 1e-6)
		}
	})

	t.Run("Exclusive midnight bounds and empty ranges avoid repeat DB or HTTP calls", func(t *testing.T) {
		m := &storagemock.MockDatabase{}
		now := time.Date(2026, time.June, 30, 10, 15, 0, 0, etLocation)
		c := &baseEversourceVPP{
			vppHistoryURL: "http://invalid-url-should-not-be-called",
			client:        common.HTTPClient(time.Second),
			cachedPrices:  make(map[string][]types.Price),
			db:            m,
			nowFunc:       func() time.Time { return now },
		}

		dayStart := time.Date(2026, time.June, 30, 0, 0, 0, 0, etLocation)
		dayEnd := dayStart.AddDate(0, 0, 1) // 2026-07-01 00:00:00 ET (exclusive)

		// Empty and inverted ranges return empty slice without touching DB or HTTP
		emptyEqual, err := c.GetConfirmedPrices(context.Background(), dayStart, dayStart)
		require.NoError(t, err)
		assert.Empty(t, emptyEqual)

		emptyInverted, err := c.GetConfirmedPrices(context.Background(), dayEnd, dayStart)
		require.NoError(t, err)
		assert.Empty(t, emptyInverted)

		// Populate ONLY 2026-06-30 (not 2026-07-01): [dayStart, dayStart+1d) and GetCurrentPrice must hit cache
		c.cachedPrices["2026-06-30"] = dailyRateToHourlyPrices(vppDailyRate{
			date:         dayStart,
			onPeakPrice:  0.15000,
			offPeakPrice: 0.08000,
		})

		dayPrices, err := c.GetConfirmedPrices(context.Background(), dayStart, dayEnd)
		require.NoError(t, err)
		assert.Len(t, dayPrices, 24)

		// Mid-hour start includes the overlapping active hour [10:00, 11:00)
		midHourPrices, err := c.GetConfirmedPrices(context.Background(), now, time.Date(2026, time.June, 30, 12, 0, 0, 0, etLocation))
		require.NoError(t, err)
		if assert.Len(t, midHourPrices, 2) {
			assert.Equal(t, time.Date(2026, time.June, 30, 10, 0, 0, 0, etLocation), midHourPrices[0].TSStart)
			assert.Equal(t, time.Date(2026, time.June, 30, 11, 0, 0, 0, etLocation), midHourPrices[1].TSStart)
		}

		curPrice, err := c.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.InDelta(t, 0.08000, curPrice.DollarsPerKWH, 1e-6)

		// Populate 2026-07-01 (tomorrow) without 2026-07-02: [today, today+2d) via GetFuturePrices must hit cache
		c.cachedPrices["2026-07-01"] = dailyRateToHourlyPrices(vppDailyRate{
			date:         dayEnd,
			onPeakPrice:  0.16000,
			offPeakPrice: 0.08500,
		})

		twoDayPrices, err := c.GetConfirmedPrices(context.Background(), dayStart, dayStart.AddDate(0, 0, 2))
		require.NoError(t, err)
		assert.Len(t, twoDayPrices, 48)

		futurePrices, err := c.GetFuturePrices(context.Background())
		require.NoError(t, err)
		// 10:00..24:00 today (14h) + 24h tomorrow = 38h
		assert.Len(t, futurePrices, 38)

		m.AssertExpectations(t)
	})

	t.Run("Cooldown skips DB and HTTP fetches for 30 minutes when only unpublished future dates are missing", func(t *testing.T) {
		var publishTomorrow atomic.Bool
		var httpCalls atomic.Int32

		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			tomorrowRow := ""
			if publishTomorrow.Load() {
				tomorrowRow = `<tr><td>07/01/2026</td><td>0.09500</td><td>0.08900</td><td>0.16000</td><td>0.08500</td></tr>`
			}
			_, _ = fmt.Fprintf(w, `
<html><body><table class="table">
<thead>
<tr><th>Date</th><th colspan="2">Last Resort Service</th><th colspan="2">Residential</th></tr>
<tr><td>&nbsp;</td><td>On-Peak</td><td>Off-Peak</td><td>On-Peak</td><td>Off-Peak</td></tr>
</thead>
<tbody>
%s
<tr><td>06/30/2026</td><td>0.09301</td><td>0.08860</td><td>0.15000</td><td>0.08000</td></tr>
</tbody>
</table></body></html>`, tomorrowRow)
		}))
		defer ts.Close()

		// Start on Tuesday 2026-06-30 at 12:30 ET before tomorrow (07/01/2026) is published
		currentNow := time.Date(2026, time.June, 30, 12, 30, 0, 0, etLocation)
		today := time.Date(2026, time.June, 30, 0, 0, 0, 0, etLocation)
		tomorrowEnd := today.AddDate(0, 0, 2)

		m := &storagemock.MockDatabase{}
		c := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        ts.Client(),
			cachedPrices:  make(map[string][]types.Price),
			db:            m,
			nowFunc:       func() time.Time { return currentNow },
		}

		// Initial GetFuturePrices misses cache & DB, fetches HTTP once, caches 06/30/2026, sets lastHistoryFetch
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today, tomorrowEnd).Return([]types.PriceState{}, nil).Once()
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today.AddDate(0, 0, -3), tomorrowEnd.AddDate(0, 0, 1)).Return([]types.PriceState{{Confirmed: true}}, nil).Once()
		m.On("UpsertUtilityPrices", mock.Anything, "eversource_ct_vpp", mock.Anything, 0).Return(nil).Once()

		future1, err := c.GetFuturePrices(context.Background())
		require.NoError(t, err)
		// 12:00..24:00 today = 12 hours (tomorrow omitted)
		assert.Len(t, future1, 12)
		assert.Equal(t, int32(1), httpCalls.Load())

		// Within 30-minute cooldown (+20m = 12:50 ET, matching 20m scheduler poll): GetFuturePrices and
		// 12h lookahead GetConfirmedPrices ([12:00 ET, tomorrow 00:50 ET), matching pkg/server/update.go)
		// must make ZERO DB or HTTP calls
		currentNow = currentNow.Add(20 * time.Minute)
		future2, err := c.GetFuturePrices(context.Background())
		require.NoError(t, err)
		assert.Len(t, future2, 12)
		assert.Equal(t, int32(1), httpCalls.Load())

		lookaheadPrices, err := c.GetConfirmedPrices(context.Background(), currentNow.Truncate(time.Hour), currentNow.Add(12*time.Hour))
		require.NoError(t, err)
		assert.Len(t, lookaheadPrices, 12)
		assert.Equal(t, int32(1), httpCalls.Load())

		// Advance past 30-minute cooldown (+11m more = +31m total = 13:01 ET) and publish tomorrow
		publishTomorrow.Store(true)
		currentNow = currentNow.Add(11 * time.Minute)

		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today, tomorrowEnd).Return([]types.PriceState{}, nil).Once()
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today.AddDate(0, 0, -3), tomorrowEnd.AddDate(0, 0, 1)).Return([]types.PriceState{{Confirmed: true}}, nil).Once()
		m.On("UpsertUtilityPrices", mock.Anything, "eversource_ct_vpp", mock.Anything, 0).Return(nil).Once()

		future3, err := c.GetFuturePrices(context.Background())
		require.NoError(t, err)
		// 13:00..24:00 today (11h) + 24h tomorrow = 35h
		assert.Len(t, future3, 35)
		assert.Equal(t, int32(2), httpCalls.Load())

		m.AssertExpectations(t)
	})

	t.Run("Bounds HTTP response body at 8 MiB and configures 30s timeout and 30m cooldown", func(t *testing.T) {
		assert.Equal(t, 30*time.Second, eversourceVPPHistoryHTTPTimeout)
		assert.Equal(t, 30*time.Minute, eversourceVPPHistoryFetchCooldown)
		assert.Equal(t, 8<<20, eversourceVPPHistoryMaxBodyBytes)

		// Serve >8 MiB of non-target padding with no closing target month table so LimitReader caps read bytes.
		var writtenBytes atomic.Int64
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			header := `<html><body><table class="table"><thead><tr><th>Date</th><th colspan="2">Residential</th></tr>` +
				`<tr><td>&nbsp;</td><td>On-Peak</td><td>Off-Peak</td></tr></thead><tbody>` +
				`<tr><td>06/30/2026</td><td>0.15000</td><td>0.08000</td></tr>`
			n, _ := w.Write([]byte(header))
			writtenBytes.Add(int64(n))
			chunk := []byte(strings.Repeat(" ", 64*1024))
			for i := 0; i < 160; i++ { // 10 MiB > 8 MiB
				nw, writeErr := w.Write(chunk)
				writtenBytes.Add(int64(nw))
				if writeErr != nil {
					return
				}
			}
		}))
		defer ts.Close()

		now := time.Date(2026, time.June, 30, 14, 0, 0, 0, etLocation)
		c := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        ts.Client(),
			cachedPrices:  make(map[string][]types.Price),
			nowFunc:       func() time.Time { return now },
		}

		curPrice, err := c.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.InDelta(t, 0.15000, curPrice.DollarsPerKWH, 1e-6)
	})

	t.Run("Cold start seeds lastHistoryFetch from DB TSUpdated to honor 30-minute cooldown", func(t *testing.T) {
		var httpCalls atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			_, _ = w.Write([]byte(`
<html><body><table class="table">
<thead>
<tr><th>Date</th><th colspan="2">Residential</th></tr>
<tr><td>&nbsp;</td><td>On-Peak</td><td>Off-Peak</td></tr>
</thead>
<tbody>
<tr><td>07/01/2026</td><td>0.16000</td><td>0.08500</td></tr>
<tr><td>06/30/2026</td><td>0.15000</td><td>0.08000</td></tr>
</tbody>
</table></body></html>`))
		}))
		defer ts.Close()

		today := time.Date(2026, time.June, 30, 0, 0, 0, 0, etLocation)
		tomorrow := today.AddDate(0, 0, 1)
		tomorrowEnd := today.AddDate(0, 0, 2)
		lastScrape := time.Date(2026, time.June, 30, 12, 0, 0, 0, etLocation)

		var todayStates, recentStates []types.PriceState
		for _, d := range []time.Time{today.AddDate(0, 0, -3), today.AddDate(0, 0, -2), today} {
			hourly := dailyRateToHourlyPrices(vppDailyRate{
				date:         d,
				onPeakPrice:  0.15000,
				offPeakPrice: 0.08000,
			})
			for _, p := range hourly {
				st := types.PriceState{
					Price:     p,
					Confirmed: true,
					TSUpdated: lastScrape,
				}
				recentStates = append(recentStates, st)
				if d.Equal(today) {
					todayStates = append(todayStates, st)
				}
			}
		}

		// Case 1: Cold-start instance at +20m (12:20 ET) runs GetCurrentPrice -> GetFuturePrices -> GetConfirmedPrices.
		poll1Now := lastScrape.Add(20 * time.Minute)
		m1 := &storagemock.MockDatabase{}
		c1 := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        ts.Client(),
			cachedPrices:  make(map[string][]types.Price),
			db:            m1,
			nowFunc:       func() time.Time { return poll1Now },
		}
		m1.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today, tomorrow).Return(todayStates, nil).Once()

		curPrice, err := c1.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.InDelta(t, 0.15000, curPrice.DollarsPerKWH, 1e-6)
		assert.Equal(t, lastScrape, c1.lastHistoryFetch)

		// Subsequent GetFuturePrices and 12h lookahead GetConfirmedPrices hit seeded cooldown with ZERO extra DB or HTTP calls.
		futPrices, err := c1.GetFuturePrices(context.Background())
		require.NoError(t, err)
		assert.Len(t, futPrices, 12)
		lookahead, err := c1.GetConfirmedPrices(context.Background(), poll1Now.Truncate(time.Hour), poll1Now.Add(12*time.Hour))
		require.NoError(t, err)
		assert.Len(t, lookahead, 12)
		assert.Equal(t, int32(0), httpCalls.Load())
		m1.AssertExpectations(t)

		// Case 2: Cold-start instance at +20m calling GetFuturePrices directly also honors seeded TSUpdated cooldown.
		m2 := &storagemock.MockDatabase{}
		c2 := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        ts.Client(),
			cachedPrices:  make(map[string][]types.Price),
			db:            m2,
			nowFunc:       func() time.Time { return poll1Now },
		}
		m2.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today, tomorrowEnd).Return(todayStates, nil).Once()

		futDirect, err := c2.GetFuturePrices(context.Background())
		require.NoError(t, err)
		assert.Len(t, futDirect, 12)
		assert.Equal(t, int32(0), httpCalls.Load())
		m2.AssertExpectations(t)

		// Case 3: Cold-start instance at +35m (12:35 ET, past 30m cooldown) scrapes HTTP to fetch tomorrow.
		poll3Now := lastScrape.Add(35 * time.Minute)
		m3 := &storagemock.MockDatabase{}
		c3 := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        ts.Client(),
			cachedPrices:  make(map[string][]types.Price),
			db:            m3,
			nowFunc:       func() time.Time { return poll3Now },
		}
		m3.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today, tomorrowEnd).Return(todayStates, nil).Once()
		m3.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today.AddDate(0, 0, -3), tomorrowEnd.AddDate(0, 0, 1)).Return(recentStates, nil).Once()
		m3.On("UpsertUtilityPrices", mock.Anything, "eversource_ct_vpp", mock.MatchedBy(func(upserted []types.PriceState) bool {
			// Recent days are unchanged; only tomorrow's 24 hours should be upserted!
			return len(upserted) == 24 && truncateDay(upserted[0].TSStart.In(etLocation)).Equal(tomorrow)
		}), 0).Return(nil).Once()

		futAfterExpiry, err := c3.GetFuturePrices(context.Background())
		require.NoError(t, err)
		assert.Len(t, futAfterExpiry, 36)
		assert.Equal(t, int32(1), httpCalls.Load())
		m3.AssertExpectations(t)
	})

	t.Run("Differential upsert skips unchanged records and writes only changed or newly published hours", func(t *testing.T) {
		var publishTomorrow atomic.Bool
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tomorrowRow := ""
			if publishTomorrow.Load() {
				tomorrowRow = `<tr><td>07/01/2026</td><td>0.16000</td><td>0.08500</td></tr>`
			}
			_, _ = fmt.Fprintf(w, `
<html><body><table class="table">
<thead>
<tr><th>Date</th><th colspan="2">Residential</th></tr>
<tr><td>&nbsp;</td><td>On-Peak</td><td>Off-Peak</td></tr>
</thead>
<tbody>
%s
<tr><td>06/30/2026</td><td>0.15000</td><td>0.08000</td></tr>
</tbody>
</table></body></html>`, tomorrowRow)
		}))
		defer ts.Close()

		currentNow := time.Date(2026, time.June, 30, 10, 0, 0, 0, etLocation)
		today := time.Date(2026, time.June, 30, 0, 0, 0, 0, etLocation)
		tomorrow := today.AddDate(0, 0, 1)
		tomorrowEnd := today.AddDate(0, 0, 2)

		var todayOnlyStates, existingRecentStates []types.PriceState
		for _, d := range []time.Time{today.AddDate(0, 0, -3), today.AddDate(0, 0, -2), today} {
			hourly := dailyRateToHourlyPrices(vppDailyRate{
				date:         d,
				onPeakPrice:  0.15000,
				offPeakPrice: 0.08000,
			})
			for _, p := range hourly {
				st := types.PriceState{
					Price:     p,
					Confirmed: true,
					TSUpdated: currentNow.Add(-2 * time.Hour),
				}
				existingRecentStates = append(existingRecentStates, st)
				if d.Equal(today) {
					todayOnlyStates = append(todayOnlyStates, st)
				}
			}
		}

		m := &storagemock.MockDatabase{}
		c := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        ts.Client(),
			cachedPrices:  make(map[string][]types.Price),
			db:            m,
			nowFunc:       func() time.Time { return currentNow },
		}

		// Scrape 1: tomorrow still unpublished; scraped records match existing DB records -> UpsertUtilityPrices NOT called!
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today, tomorrowEnd).Return(todayOnlyStates, nil).Once()
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today.AddDate(0, 0, -3), tomorrowEnd.AddDate(0, 0, 1)).Return(existingRecentStates, nil).Once()

		fut1, err := c.GetFuturePrices(context.Background())
		require.NoError(t, err)
		assert.Len(t, fut1, 15)

		// Scrape 2 after 31 minutes: tomorrow is published -> ONLY tomorrow's 24 hours are upserted!
		publishTomorrow.Store(true)
		currentNow = currentNow.Add(31 * time.Minute)
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today, tomorrowEnd).Return(todayOnlyStates, nil).Once()
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today.AddDate(0, 0, -3), tomorrowEnd.AddDate(0, 0, 1)).Return(existingRecentStates, nil).Once()
		m.On("UpsertUtilityPrices", mock.Anything, "eversource_ct_vpp", mock.MatchedBy(func(upserted []types.PriceState) bool {
			if len(upserted) != 24 {
				return false
			}
			for _, ps := range upserted {
				if !ps.Confirmed || !truncateDay(ps.TSStart.In(etLocation)).Equal(tomorrow) {
					return false
				}
			}
			return true
		}), 0).Return(nil).Once()

		fut2, err := c.GetFuturePrices(context.Background())
		require.NoError(t, err)
		assert.Len(t, fut2, 38)
		m.AssertExpectations(t)

		// Friday case: fillEversourceVPPWeekendRates synthesizes Sunday (targetEnd = today + 2d).
		// Verify a second scrape when Sunday is already in existingRecent does NOT re-upsert Sunday's 24 hours.
		friHTML := `
<html><body><table class="table">
<thead>
<tr><th>Date</th><th colspan="2">Residential</th></tr>
<tr><td>&nbsp;</td><td>On-Peak</td><td>Off-Peak</td></tr>
</thead>
<tbody>
<tr><td>06/26/2026</td><td>0.15000</td><td>0.08000</td></tr>
</tbody>
</table></body></html>`
		tsFri := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(friHTML))
		}))
		defer tsFri.Close()

		friNow := time.Date(2026, time.June, 26, 10, 0, 0, 0, etLocation) // Friday
		friDay := time.Date(2026, time.June, 26, 0, 0, 0, 0, etLocation)
		satDay := friDay.AddDate(0, 0, 1)
		sunDay := friDay.AddDate(0, 0, 2) // targetEnd
		monDay := friDay.AddDate(0, 0, 3) // targetEnd.AddDate(0, 0, 1)

		var friExistingRecent []types.PriceState
		for _, d := range []struct {
			day     time.Time
			onPeak  float64
			offPeak float64
		}{
			{friDay, 0.15000, 0.08000},
			{satDay, 0.08000, 0.08000},
			{sunDay, 0.08000, 0.08000},
		} {
			for _, p := range dailyRateToHourlyPrices(vppDailyRate{
				date:         d.day,
				onPeakPrice:  d.onPeak,
				offPeakPrice: d.offPeak,
			}) {
				friExistingRecent = append(friExistingRecent, types.PriceState{
					Price:     p,
					Confirmed: true,
					TSUpdated: friNow.Add(-2 * time.Hour),
				})
			}
		}

		mFri := &storagemock.MockDatabase{}
		cFri := &baseEversourceVPP{
			vppHistoryURL: tsFri.URL,
			client:        tsFri.Client(),
			cachedPrices:  make(map[string][]types.Price),
			db:            mFri,
			nowFunc:       func() time.Time { return friNow },
		}

		// Querying [friDay, monDay) misses unpublished Monday in Step 2 (with expired TSUpdated), triggering a scrape.
		// Because GetUtilityPrices queries [friDay-3d, monDay), Sunday (targetEnd) is included in existingRecent
		// and UpsertUtilityPrices is NOT called at all.
		mFri.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", friDay, monDay.AddDate(0, 0, 1)).Return(friExistingRecent, nil).Once()
		mFri.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", friDay.AddDate(0, 0, -3), monDay).Return(friExistingRecent, nil).Once()

		confirmedFriSun, err := cFri.GetConfirmedPrices(context.Background(), friDay, monDay.AddDate(0, 0, 1))
		require.NoError(t, err)
		assert.Len(t, confirmedFriSun, 72) // Friday + Saturday + Sunday contiguous prefix before unpublished Monday
		mFri.AssertExpectations(t)
	})

	t.Run("Scrape timeout or error returns cached prices when today is present and fails when today is missing", func(t *testing.T) {
		var httpCalls atomic.Int32
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			select {
			case <-time.After(150 * time.Millisecond):
				w.WriteHeader(http.StatusGatewayTimeout)
			case <-r.Context().Done():
			}
		}))
		defer ts.Close()

		shortClient := ts.Client()
		shortClient.Timeout = 30 * time.Millisecond

		currentNow := time.Date(2026, time.June, 30, 14, 15, 0, 0, etLocation)
		today := time.Date(2026, time.June, 30, 0, 0, 0, 0, etLocation)
		tomorrowEnd := today.AddDate(0, 0, 2)

		// 1. When cachedPrices and DB lack today, scrape failure returns an error.
		mEmpty := &storagemock.MockDatabase{}
		cMissing := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        shortClient,
			cachedPrices:  make(map[string][]types.Price),
			db:            mEmpty,
			nowFunc:       func() time.Time { return currentNow },
		}
		mEmpty.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today, today.AddDate(0, 0, 1)).Return([]types.PriceState{}, nil).Once()

		_, errMissing := cMissing.GetCurrentPrice(context.Background())
		assert.Error(t, errMissing)
		assert.Equal(t, int32(1), httpCalls.Load())
		mEmpty.AssertExpectations(t)

		// 2. When DB has today (with expired TSUpdated) and tomorrow is missing, scrape timeout preserves today's prices,
		// advances lastHistoryFetch, and avoids repeated timeouts during the 30-minute cooldown.
		todayHourly := dailyRateToHourlyPrices(vppDailyRate{
			date:         today,
			onPeakPrice:  0.15000,
			offPeakPrice: 0.08000,
		})
		todayDBStates := make([]types.PriceState, 0, len(todayHourly))
		for _, p := range todayHourly {
			todayDBStates = append(todayDBStates, types.PriceState{
				Price:     p,
				Confirmed: true,
				TSUpdated: currentNow.Add(-2 * time.Hour),
			})
		}

		mCached := &storagemock.MockDatabase{}
		cCached := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        shortClient,
			cachedPrices:  make(map[string][]types.Price),
			db:            mCached,
			nowFunc:       func() time.Time { return currentNow },
		}
		mCached.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", today, tomorrowEnd).Return(todayDBStates, nil).Once()

		futPrices, err := cCached.GetFuturePrices(context.Background())
		require.NoError(t, err)
		// 14:00..24:00 today = 10 hours preserved from DB/cache
		assert.Len(t, futPrices, 10)
		assert.Equal(t, currentNow, cCached.lastHistoryFetch)
		assert.Equal(t, int32(2), httpCalls.Load())

		// Follow-up GetCurrentPrice, GetFuturePrices, and GetConfirmedPrices within 30m hit cache without touching HTTP or DB.
		currentNow = currentNow.Add(20 * time.Minute)
		curPrice, err := cCached.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.InDelta(t, 0.15000, curPrice.DollarsPerKWH, 1e-6)

		futPrices2, err := cCached.GetFuturePrices(context.Background())
		require.NoError(t, err)
		assert.Len(t, futPrices2, 10)

		confirmedToday, err := cCached.GetConfirmedPrices(context.Background(), today, tomorrowEnd)
		require.NoError(t, err)
		assert.Len(t, confirmedToday, 24)
		assert.Equal(t, int32(2), httpCalls.Load())
		mCached.AssertExpectations(t)

		// 3. When today is cached in memory/DB (with expired TSUpdated) but an earlier requested day
		// (yesterday) in [yesterday, tomorrowEnd) is missing from both memory and DB, scrape failure
		// returns an error instead of partial today-only prices.
		yesterday := today.AddDate(0, 0, -1)
		mMissingPast := &storagemock.MockDatabase{}
		cMissingPast := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        shortClient,
			cachedPrices: map[string][]types.Price{
				today.Format("2006-01-02"): todayHourly,
			},
			db:      mMissingPast,
			nowFunc: func() time.Time { return currentNow },
		}
		mMissingPast.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", yesterday, tomorrowEnd).Return(todayDBStates, nil).Once()

		partialPrices, errMissingPast := cMissingPast.GetConfirmedPrices(context.Background(), yesterday, tomorrowEnd)
		assert.Error(t, errMissingPast)
		assert.Nil(t, partialPrices)
		assert.NotEqual(t, currentNow, cMissingPast.lastHistoryFetch)
		assert.Equal(t, int32(3), httpCalls.Load())
		mMissingPast.AssertExpectations(t)
	})

	t.Run("Delayed weekday and unavailable cells synthesize unconfirmed fallback and upgrade after cooldown", func(t *testing.T) {
		var publishFriday atomic.Bool
		var httpCalls atomic.Int32

		// Wednesday 11/25/2026 is published (0.15200 / 0.08400);
		// Thursday 11/26/2026 (Thanksgiving) has "unavailable" cells;
		// Friday 11/27/2026 (today) is delayed initially and published later;
		// Monday 11/30/2026 (future weekday) is unpublished.
		ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			httpCalls.Add(1)
			fridayRow := ""
			if publishFriday.Load() {
				fridayRow = `<tr><td>11/27/2026</td><td>0.16800</td><td>0.08900</td></tr>`
			}
			_, _ = fmt.Fprintf(w, `
<html><body><table class="table">
<thead>
<tr><th>Date</th><th colspan="2">Residential</th></tr>
<tr><td>&nbsp;</td><td>On-Peak</td><td>Off-Peak</td></tr>
</thead>
<tbody>
%s
<tr><td>11/26/2026</td><td>unavailable</td><td>unavailable</td></tr>
<tr><td>11/25/2026</td><td>0.15200</td><td>0.08400</td></tr>
</tbody>
</table></body></html>`, fridayRow)
		}))
		defer ts.Close()

		wedStart := time.Date(2026, time.November, 25, 0, 0, 0, 0, etLocation)
		thuStart := time.Date(2026, time.November, 26, 0, 0, 0, 0, etLocation)
		friStart := time.Date(2026, time.November, 27, 0, 0, 0, 0, etLocation)
		satStart := time.Date(2026, time.November, 28, 0, 0, 0, 0, etLocation)
		sunStart := time.Date(2026, time.November, 29, 0, 0, 0, 0, etLocation)
		monStart := time.Date(2026, time.November, 30, 0, 0, 0, 0, etLocation)

		currentNow := time.Date(2026, time.November, 27, 13, 15, 0, 0, etLocation) // Friday 1:15 PM ET (On-Peak)
		m := &storagemock.MockDatabase{}
		c := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        ts.Client(),
			cachedPrices:  make(map[string][]types.Price),
			db:            m,
			nowFunc:       func() time.Time { return currentNow },
		}

		var initialUpsert []types.PriceState
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", friStart, satStart).Return([]types.PriceState{}, nil).Once()
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", friStart.AddDate(0, 0, -3), monStart).Return([]types.PriceState{{Confirmed: true}}, nil).Once()
		m.On("UpsertUtilityPrices", mock.Anything, "eversource_ct_vpp", mock.MatchedBy(func(upserted []types.PriceState) bool {
			initialUpsert = append([]types.PriceState(nil), upserted...)
			// Wednesday confirmed (true), Thursday & Friday unconfirmed (false), Saturday & Sunday weekend confirmed (true)
			for _, ps := range upserted {
				d := truncateDay(ps.TSStart.In(etLocation))
				if d.Equal(thuStart) || d.Equal(friStart) {
					if ps.Confirmed {
						return false
					}
				} else if !ps.Confirmed {
					return false
				}
			}
			return len(upserted) > 0
		}), 0).Return(nil).Once()

		// 1. GetCurrentPrice on delayed Friday serves donor On-Peak rate (0.15200 from Wednesday)
		curPrice, err := c.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.InDelta(t, 0.15200, curPrice.DollarsPerKWH, 1e-6)
		assert.Equal(t, "Eversource CT VPP On-Peak", curPrice.PeriodName)
		assert.Equal(t, int32(1), httpCalls.Load())

		// 2. GetFuturePrices serves Friday's remaining unconfirmed hours (11h) + synthesized Saturday Off-Peak (24h) = 35h
		futPrices, err := c.GetFuturePrices(context.Background())
		require.NoError(t, err)
		assert.Len(t, futPrices, 35)
		assert.InDelta(t, 0.08400, futPrices[0].DollarsPerKWH+0, 0.1) // sanity check valid float
		assert.InDelta(t, 0.15200, futPrices[0].DollarsPerKWH, 1e-6)  // 13:00-14:00 On-Peak
		assert.InDelta(t, 0.08400, futPrices[7].DollarsPerKWH, 1e-6)  // 20:00-21:00 Off-Peak
		assert.Equal(t, int32(1), httpCalls.Load())

		// 3. GetConfirmedPrices across [Wednesday, Sunday) stops at the first unconfirmed day (Thursday),
		// returning ONLY the contiguous confirmed Wednesday prefix (24h) without leaking synthesized Saturday!
		confirmedBefore, err := c.GetConfirmedPrices(context.Background(), wedStart, sunStart)
		require.NoError(t, err)
		if assert.Len(t, confirmedBefore, 24) {
			for _, p := range confirmedBefore {
				assert.Equal(t, wedStart, truncateDay(p.TSStart.In(etLocation)))
			}
		}
		// Friday 13:15 ET 12h lookahead [fri 13:00, sat 01:15) (matching pkg/server/update.go) returns empty
		// while Friday is unconfirmed rather than leaking synthesized Saturday 00:00..02:00.
		friLookaheadBefore, err := c.GetConfirmedPrices(context.Background(), currentNow.Truncate(time.Hour), currentNow.Add(12*time.Hour))
		require.NoError(t, err)
		assert.Empty(t, friLookaheadBefore)
		assert.Equal(t, int32(1), httpCalls.Load())

		// 4. Verify unpublished future weekday (Monday 11/30 when queried on Sunday) is NOT synthesized.
		_, hasMon := c.cachedPrices["2026-11-30"]
		assert.False(t, hasMon, "unpublished future weekdays after today must not be synthesized")

		// 5. Within 30-minute cooldown (+20m = 13:35 ET), warm instance and cold-start instance do not re-scrape.
		currentNow = currentNow.Add(20 * time.Minute)
		curCooldown, err := c.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.InDelta(t, 0.15200, curCooldown.DollarsPerKWH, 1e-6)
		assert.Equal(t, int32(1), httpCalls.Load())

		var friDBStates []types.PriceState
		for _, ps := range initialUpsert {
			if truncateDay(ps.TSStart.In(etLocation)).Equal(friStart) {
				friDBStates = append(friDBStates, ps)
			}
		}
		mCold := &storagemock.MockDatabase{}
		cCold := &baseEversourceVPP{
			vppHistoryURL: ts.URL,
			client:        ts.Client(),
			cachedPrices:  make(map[string][]types.Price),
			db:            mCold,
			nowFunc:       func() time.Time { return currentNow },
		}
		mCold.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", friStart, satStart).Return(friDBStates, nil).Once()
		coldCur, err := cCold.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.InDelta(t, 0.15200, coldCur.DollarsPerKWH, 1e-6)
		coldConfirmed, err := cCold.GetConfirmedPrices(context.Background(), friStart, satStart)
		require.NoError(t, err)
		assert.Empty(t, coldConfirmed)
		assert.Equal(t, int32(1), httpCalls.Load())
		mCold.AssertExpectations(t)

		// 6. After 30-minute cooldown expires (+11m more = +31m total = 13:46 ET), Eversource publishes Friday (0.16800 / 0.08900).
		// GetCurrentPrice triggers re-scrape, upgrades Friday to Confirmed: true in memory and DB, and updates weekend donor!
		publishFriday.Store(true)
		currentNow = currentNow.Add(11 * time.Minute)

		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", friStart, satStart).Return(friDBStates, nil).Once()
		m.On("GetUtilityPrices", mock.Anything, "eversource_ct_vpp", friStart.AddDate(0, 0, -3), monStart).Return(initialUpsert, nil).Once()
		m.On("UpsertUtilityPrices", mock.Anything, "eversource_ct_vpp", mock.MatchedBy(func(upserted []types.PriceState) bool {
			hasUpgradedFriday := false
			for _, ps := range upserted {
				d := truncateDay(ps.TSStart.In(etLocation))
				if d.Equal(friStart) {
					if !ps.Confirmed {
						return false
					}
					hasUpgradedFriday = true
				}
				// Unchanged Wednesday and unconfirmed Thursday must NOT be rewritten!
				if d.Equal(wedStart) || d.Equal(thuStart) {
					return false
				}
			}
			return hasUpgradedFriday
		}), 0).Return(nil).Once()

		upgradedCur, err := c.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.InDelta(t, 0.16800, upgradedCur.DollarsPerKWH, 1e-6)
		assert.Equal(t, int32(2), httpCalls.Load())

		// [Wednesday, Sunday) still stops at unavailable Thursday (24h Wednesday prefix),
		// while [Friday, Sunday) and the 12h lookahead now return confirmed Friday + Saturday!
		confirmedWedPrefix, err := c.GetConfirmedPrices(context.Background(), wedStart, sunStart)
		require.NoError(t, err)
		assert.Len(t, confirmedWedPrefix, 24)

		confirmedFriSat, err := c.GetConfirmedPrices(context.Background(), friStart, sunStart)
		require.NoError(t, err)
		if assert.Len(t, confirmedFriSat, 48) {
			assert.InDelta(t, 0.16800, confirmedFriSat[13].DollarsPerKWH, 1e-6) // Friday 13:00 On-Peak
			assert.InDelta(t, 0.08900, confirmedFriSat[24].DollarsPerKWH, 1e-6) // Saturday 00:00 Off-Peak
		}

		// Mid-hour 12h lookahead [fri 13:46, sat 01:46) includes active hour [13:00, 14:00) through [sat 01:00, 02:00) = 13h.
		friLookaheadAfter, err := c.GetConfirmedPrices(context.Background(), currentNow, currentNow.Add(12*time.Hour))
		require.NoError(t, err)
		if assert.Len(t, friLookaheadAfter, 13) {
			assert.Equal(t, time.Date(2026, time.November, 27, 13, 0, 0, 0, etLocation), friLookaheadAfter[0].TSStart)
			assert.Equal(t, time.Date(2026, time.November, 28, 1, 0, 0, 0, etLocation), friLookaheadAfter[12].TSStart)
		}

		m.AssertExpectations(t)
	})

	t.Run("DST spring-forward emits 23 hourly prices and fall-back emits 25 hourly prices", func(t *testing.T) {
		// 2026-03-08: Spring-forward Sunday (clocks jump 01:59:59 EST -> 03:00:00 EDT)
		springDay := time.Date(2026, time.March, 8, 0, 0, 0, 0, etLocation)
		springPrices := dailyRateToHourlyPrices(vppDailyRate{
			date:         springDay,
			onPeakPrice:  0.15000,
			offPeakPrice: 0.08000,
		})
		if assert.Len(t, springPrices, 23) {
			assert.Equal(t, springDay, springPrices[0].TSStart)
			assert.Equal(t, springDay.AddDate(0, 0, 1), springPrices[22].TSEnd)
			for i, p := range springPrices {
				assert.Equal(t, time.Hour, p.TSEnd.Sub(p.TSStart))
				assert.NotEqual(t, 2, p.TSStart.In(etLocation).Hour(), "02:00 local hour should not exist on spring-forward day")
				if i > 0 {
					assert.Equal(t, springPrices[i-1].TSEnd, p.TSStart)
				}
			}
		}

		// 2026-11-01: Fall-back Sunday (clocks repeat 01:00 EDT -> 01:00 EST)
		fallDay := time.Date(2026, time.November, 1, 0, 0, 0, 0, etLocation)
		fallPrices := dailyRateToHourlyPrices(vppDailyRate{
			date:         fallDay,
			onPeakPrice:  0.15000,
			offPeakPrice: 0.08500,
		})
		if assert.Len(t, fallPrices, 25) {
			assert.Equal(t, fallDay, fallPrices[0].TSStart)
			assert.Equal(t, fallDay.AddDate(0, 0, 1), fallPrices[24].TSEnd)

			// Index 1 is 01:00 EDT (-04:00), Index 2 is 01:00 EST (-05:00)
			zone1, offset1 := fallPrices[1].TSStart.Zone()
			zone2, offset2 := fallPrices[2].TSStart.Zone()
			assert.Equal(t, 1, fallPrices[1].TSStart.Hour())
			assert.Equal(t, "EDT", zone1)
			assert.Equal(t, -4*3600, offset1)

			assert.Equal(t, 1, fallPrices[2].TSStart.Hour())
			assert.Equal(t, "EST", zone2)
			assert.Equal(t, -5*3600, offset2)

			for i, p := range fallPrices {
				assert.Equal(t, time.Hour, p.TSEnd.Sub(p.TSStart))
				if i > 0 {
					assert.Equal(t, fallPrices[i-1].TSEnd, p.TSStart)
				}
			}

			// Verify GetCurrentPrice finds 01:30 EST (-05:00) during repeated fall-back hour
			fallBackSecondOneThirty := fallPrices[2].TSStart.Add(30 * time.Minute)
			c := &baseEversourceVPP{
				cachedPrices: map[string][]types.Price{
					"2026-11-01": fallPrices,
				},
				nowFunc: func() time.Time { return fallBackSecondOneThirty },
			}
			curPrice, err := c.GetCurrentPrice(context.Background())
			require.NoError(t, err)
			assert.Equal(t, fallPrices[2].TSStart, curPrice.TSStart)
			assert.InDelta(t, 0.08500, curPrice.DollarsPerKWH, 1e-6)
		}
	})

	t.Run("Integration_RealAPI", func(t *testing.T) {
		if testing.Short() {
			t.Skip("skipping live Eversource VPP integration test in short mode")
		}
		if os.Getenv("RATERUDDER_LIVE_API_TESTS") != "1" {
			t.Skip("skipping live Eversource VPP integration test: set RATERUDDER_LIVE_API_TESTS=1 to run")
		}

		var liveBase *baseEversourceVPP
		curPrice, err := retryLiveAPIIntegration(t, "eversource_vpp", func() (types.Price, error) {
			b := &baseEversourceVPP{
				vppHistoryURL: "https://www.eversource.com/clp/vpp/vpphistory.aspx",
				client:        common.HTTPClient(eversourceVPPHistoryHTTPTimeout),
				cachedPrices:  make(map[string][]types.Price),
			}
			reqCtx, cancel := context.WithTimeout(context.Background(), eversourceVPPHistoryHTTPTimeout)
			defer cancel()
			p, fetchErr := b.GetCurrentPrice(reqCtx)
			if fetchErr != nil {
				return types.Price{}, fetchErr
			}
			liveBase = b
			return p, nil
		})
		require.NoError(t, err)
		require.NotNil(t, liveBase)

		assert.False(t, curPrice.TSStart.IsZero())
		assert.Equal(t, time.Hour, curPrice.TSEnd.Sub(curPrice.TSStart))
		assert.Greater(t, curPrice.DollarsPerKWH, 0.0)
		assert.Less(t, curPrice.DollarsPerKWH, 2.0)
		assert.Contains(t, []string{"Eversource CT VPP On-Peak", "Eversource CT VPP Off-Peak"}, curPrice.PeriodName)

		// Verify recent 7-day history parsed from the same live page contains both On-Peak and Off-Peak rates.
		todayET := truncateDay(liveBase.now().In(etLocation))
		confirmed, err := liveBase.GetConfirmedPrices(context.Background(), todayET.AddDate(0, 0, -7), todayET)
		require.NoError(t, err)
		if assert.GreaterOrEqual(t, len(confirmed), 120) {
			seenPeriods := make(map[string]bool)
			for i, p := range confirmed {
				assert.Equal(t, time.Hour, p.TSEnd.Sub(p.TSStart))
				assert.Greater(t, p.DollarsPerKWH, 0.0)
				assert.Less(t, p.DollarsPerKWH, 2.0)
				seenPeriods[p.PeriodName] = true
				if i > 0 {
					assert.Equal(t, confirmed[i-1].TSEnd, p.TSStart)
				}
			}
			assert.True(t, seenPeriods["Eversource CT VPP On-Peak"], "expected weekday On-Peak prices in recent 7-day history")
			assert.True(t, seenPeriods["Eversource CT VPP Off-Peak"], "expected Off-Peak prices in recent 7-day history")
		}

		// Verify end-to-end SiteFees layering on top of the live scraped VPP prices.
		siteFees := &SiteFees{
			base:   liveBase,
			siteID: "site-live-ct",
		}
		require.NoError(t, siteFees.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "eversource",
			UtilityRate:     "eversource_ct_vpp",
		}))
		siteCurPrice, err := siteFees.GetCurrentPrice(context.Background())
		require.NoError(t, err)
		assert.Greater(t, siteCurPrice.DollarsPerKWH, curPrice.DollarsPerKWH)
		assert.Contains(t, []string{"On-Peak", "Off-Peak"}, siteCurPrice.PeriodName)
	})
}

func TestEversourceVPP(t *testing.T) {
	t.Run("default options return no VPP periods", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "eversource",
			UtilityRate:     "eversource_ct_rate_1",
		})
		require.NoError(t, err)

		vppInfo, err := u.GetVPPInfo(context.Background())
		require.NoError(t, err)
		assert.Empty(t, vppInfo.Mandatory)
	})

	t.Run("ess-passive option returns correct periods", func(t *testing.T) {
		u := &genericTOU{}
		err := u.ApplySettings(context.Background(), types.Settings{
			UtilityProvider: "eversource",
			UtilityRate:     "eversource_ct_rate_1",
			UtilityRateOptions: types.UtilityRateOptions{
				VPPProgram: "ess-passive",
			},
		})
		require.NoError(t, err)

		vppInfo, err := u.GetVPPInfo(context.Background())
		require.NoError(t, err)
		// 3 months (June, July, August) per year * 2 years (2026, 2027) = 6 periods
		require.Len(t, vppInfo.Mandatory, 6)

		for _, p := range vppInfo.Mandatory {
			assert.Equal(t, 20.0, p.ReserveSOC)
			require.Len(t, p.Hours, 1)
			assert.Equal(t, 17, p.Hours[0].HourStart)
			assert.Equal(t, 20, p.Hours[0].HourEnd)
			assert.Equal(t, []time.Weekday{time.Monday, time.Tuesday, time.Wednesday, time.Thursday, time.Friday}, p.DaysOfTheWeek)
		}

		// Helper to check if a specific time is covered by VPP periods
		isVPPHour := func(tVal time.Time) bool {
			for _, p := range vppInfo.Mandatory {
				contains, _, err := p.Contains(tVal)
				if err == nil && contains {
					return true
				}
			}
			return false
		}

		// 2026 tests (Juneteenth June 19 is Friday -> holiday, Independence Day July 4 is Saturday -> holiday)
		// June 18, 2026 is Thursday, 6 PM -> Weekday, VPP hour -> should be VPP
		assert.True(t, isVPPHour(time.Date(2026, time.June, 18, 18, 0, 0, 0, etLocation)))
		// June 18, 2026 is Thursday, 4 PM -> outside hours -> should NOT be VPP
		assert.False(t, isVPPHour(time.Date(2026, time.June, 18, 16, 0, 0, 0, etLocation)))
		// June 18, 2026 is Thursday, 9 PM -> outside hours -> should NOT be VPP
		assert.False(t, isVPPHour(time.Date(2026, time.June, 18, 21, 0, 0, 0, etLocation)))

		// Weekend check: June 20, 2026 is Saturday, 6 PM -> weekend -> should NOT be VPP
		assert.False(t, isVPPHour(time.Date(2026, time.June, 20, 18, 0, 0, 0, etLocation)))

		// Holiday check 2026: Juneteenth June 19, 2026 is a Friday -> holiday -> should NOT be VPP
		assert.False(t, isVPPHour(time.Date(2026, time.June, 19, 18, 0, 0, 0, etLocation)))

		// July 3, 2026 is Friday, 6 PM -> not holiday -> should be VPP
		assert.True(t, isVPPHour(time.Date(2026, time.July, 3, 18, 0, 0, 0, etLocation)))
		// July 4, 2026 is Saturday -> weekend + holiday -> should NOT be VPP
		assert.False(t, isVPPHour(time.Date(2026, time.July, 4, 18, 0, 0, 0, etLocation)))
		// July 6, 2026 is Monday -> not holiday -> should be VPP
		assert.True(t, isVPPHour(time.Date(2026, time.July, 6, 18, 0, 0, 0, etLocation)))

		// 2027 tests (July 4, 2027 is Sunday -> not shifted, so July 4 is the holiday, and July 5 is a regular weekday VPP day)
		// July 2, 2027 is Friday, 6 PM -> should be VPP
		assert.True(t, isVPPHour(time.Date(2027, time.July, 2, 18, 0, 0, 0, etLocation)))
		// July 4, 2027 is Sunday -> weekend -> should NOT be VPP
		assert.False(t, isVPPHour(time.Date(2027, time.July, 4, 18, 0, 0, 0, etLocation)))
		// July 5, 2027 is Monday -> regular weekday VPP day (July 4 not shifted to Monday for VPP) -> should be VPP
		assert.True(t, isVPPHour(time.Date(2027, time.July, 5, 18, 0, 0, 0, etLocation)))
		// July 6, 2027 is Tuesday, 6 PM -> should be VPP
		assert.True(t, isVPPHour(time.Date(2027, time.July, 6, 18, 0, 0, 0, etLocation)))
	})
}
