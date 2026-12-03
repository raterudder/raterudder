package controller

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"sort"
	"testing"
	"time"

	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCalculateWeatherSolar(t *testing.T) {
	ctx := context.Background()
	loc := types.SiteLocation{
		Latitude:  41.8781,
		Longitude: -87.6298,
	}

	t.Run("basic projection", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC), GTI: 400, TemperatureC: 25},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		assert.NotEmpty(t, results)

		// 12:00 has history, so it should calibrate efficiency
		// Irradiance 800, Solar 10 -> Efficiency = 10 / (800 * TempFactor(1) * SnowFactor(1)) = 0.0125
		// 13:00 projection: 400 * 0.0125 = 5.0
		val13 := results[time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC).Unix()]
		assert.InDelta(t, 5.24, val13.SolarKWH, 0.1)
	})

	t.Run("clipping cap", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 10, 0, 0, 0, time.UTC), SolarKWH: 5.0},
			{TSHourStart: time.Date(2024, 1, 1, 11, 0, 0, 0, time.UTC), SolarKWH: 5.0},
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 5.0},
			{TSHourStart: time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC), SolarKWH: 5.0},
			{TSHourStart: time.Date(2024, 1, 1, 14, 0, 0, 0, time.UTC), SolarKWH: 5.0},
			{TSHourStart: time.Date(2024, 1, 1, 15, 0, 0, 0, time.UTC), SolarKWH: 5.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 1000},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		val12 := results[time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC).Unix()]
		// Should learn clipping cap of 5.0
		assert.LessOrEqual(t, val12.SolarKWH, 5.0001)
	})

	t.Run("clipping cap learned with 3 occurrences", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0},
			{TSHourStart: time.Date(2024, 1, 2, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0},
			{TSHourStart: time.Date(2024, 1, 3, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 1000, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 2, 12, 0, 0, 0, time.UTC), GTI: 1000, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 3, 12, 0, 0, 0, time.UTC), GTI: 1000, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 4, 12, 0, 0, 0, time.UTC), GTI: 1500, TemperatureC: 25},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		val12 := results[time.Date(2024, 1, 4, 12, 0, 0, 0, time.UTC).Unix()]
		// Should learn clipping cap of 10.0, so the forecast for GTI=1500 is capped at 10.0.
		assert.LessOrEqual(t, val12.SolarKWH, 10.0001)
	})

	t.Run("clipping cap not learned with 2 occurrences", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0},
			{TSHourStart: time.Date(2024, 1, 2, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 1000, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 2, 12, 0, 0, 0, time.UTC), GTI: 1000, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 4, 12, 0, 0, 0, time.UTC), GTI: 1500, TemperatureC: 25},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		val12 := results[time.Date(2024, 1, 4, 12, 0, 0, 0, time.UTC).Unix()]
		// With only 2 occurrences, no clipping cap is learned, so ImprovedSolar should be unclipped (~15.0).
		assert.Greater(t, val12.SolarKWH, 14.0)
	})

	t.Run("curtailed history ignored", func(t *testing.T) {
		history := []types.EnergyStats{
			// Curtailed hour: export=0, battery=100. Should be ignored.
			{TSHourStart: time.Date(2024, 1, 1, 11, 0, 0, 0, time.UTC), SolarKWH: 2.0, GridExportKWH: 0.0, MaxBatterySOC: 100},
			// Valid hour:
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0, MaxBatterySOC: 100},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 11, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
				},
			},
		}
		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		// Efficiency should be learned ONLY from 12:00 (10.0 / 800 * ...)
		// Not from 11:00 (which would drag efficiency down)
		val13 := results[time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC).Unix()]
		assert.InDelta(t, 10.0, val13.SolarKWH, 0.1)
	})

	t.Run("snow effects", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					// Valid history hour
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 1000, TemperatureC: 0, SnowDepthCM: 0},
					// Heavy snow prediction
					{TSHourStart: time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC), GTI: 1000, TemperatureC: 0, SnowDepthCM: 6.0},
					// Partial snow prediction
					{TSHourStart: time.Date(2024, 1, 1, 14, 0, 0, 0, time.UTC), GTI: 1000, TemperatureC: 0, SnowDepthCM: 1.0},
					// Dusting
					{TSHourStart: time.Date(2024, 1, 1, 15, 0, 0, 0, time.UTC), GTI: 1000, TemperatureC: 0, SnowDepthCM: 0.1},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		assert.Equal(t, 0.0, results[time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC).Unix()].SnowFactor)
		assert.Equal(t, 0.1, results[time.Date(2024, 1, 1, 14, 0, 0, 0, time.UTC).Unix()].SnowFactor)
		assert.Equal(t, 0.7, results[time.Date(2024, 1, 1, 15, 0, 0, 0, time.UTC).Unix()].SnowFactor)

		// Ensure output generation scales down accordingly
		baseSolar := results[time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC).Unix()].SolarKWH
		assert.Equal(t, 0.0, results[time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC).Unix()].SolarKWH)
		assert.InDelta(t, baseSolar*0.1, results[time.Date(2024, 1, 1, 14, 0, 0, 0, time.UTC).Unix()].SolarKWH, 0.01)
		assert.InDelta(t, baseSolar*0.7, results[time.Date(2024, 1, 1, 15, 0, 0, 0, time.UTC).Unix()].SolarKWH, 0.01)
	})

	t.Run("fallback to GHI", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					// GTI is missing (0)
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GHI: 800, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC), GHI: 400, TemperatureC: 25},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		// Should use GHI for calculation
		val12 := results[time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC).Unix()]
		val13 := results[time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC).Unix()]

		assert.Equal(t, 800.0, val12.Irradiance)
		assert.Equal(t, 400.0, val13.Irradiance)
		assert.InDelta(t, 5.24, val13.SolarKWH, 0.1) // proportional to 10
	})

	t.Run("ignore current hour", func(t *testing.T) {
		currentHour := time.Now().Truncate(time.Hour)
		yesterdayHour := currentHour.Add(-24 * time.Hour)
		futureHour := currentHour.Add(time.Hour)

		history := []types.EnergyStats{
			// Yesterday's hour: should be used for calibration (yields efficiency = 10.0 / theoretical)
			{TSHourStart: yesterdayHour, SolarKWH: 10.0, GridExportKWH: 5.0},
			// Current hour: has high actual solar (e.g. 50.0) but should be IGNORED for calibration
			{TSHourStart: currentHour, SolarKWH: 50.0, GridExportKWH: 25.0},
		}

		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: yesterdayHour, GTI: 800, TemperatureC: 25},
					{TSHourStart: currentHour, GTI: 800, TemperatureC: 25},
					{TSHourStart: futureHour, GTI: 800, TemperatureC: 25},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, currentHour, history, weather, loc)
		assert.NotEmpty(t, results)

		valYesterday := results[yesterdayHour.Unix()]
		valCurrent := results[currentHour.Unix()]
		valFuture := results[futureHour.Unix()]

		// If current hour was ignored for calibration:
		// 1. Learned efficiency is based ONLY on yesterday (which yields 10.0 ImprovedSolar).
		// 2. Both currentHour and futureHour (both having GTI 800) should project exactly around 10.0 ImprovedSolar.
		// 3. Neither should be 50.0 (the actual value of current hour), and neither should be 0.0.
		assert.InDelta(t, 10.0, valYesterday.SolarKWH, 0.1)
		assert.InDelta(t, 10.0, valCurrent.SolarKWH, 0.1)
		assert.InDelta(t, 10.0, valFuture.SolarKWH, 0.1)
	})

	t.Run("empty history and weather", func(t *testing.T) {
		results, _ := CalculateWeatherSolar(ctx, time.Time{}, nil, nil, loc)
		assert.Empty(t, results)
	})

	t.Run("empty history with weather", func(t *testing.T) {
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
				},
			},
		}
		results, _ := CalculateWeatherSolar(ctx, time.Time{}, nil, weather, loc)
		// Should have entries but with zero solar (no calibration data)
		assert.Len(t, results, 1)
		val := results[time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC).Unix()]
		assert.Equal(t, 0.0, val.SolarKWH, "no history means no efficiency, so zero projection")
	})

	t.Run("history with no matching weather", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					// Different timestamp than history
					{TSHourStart: time.Date(2024, 2, 1, 12, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
				},
			},
		}
		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		// Weather hour exists but no matching history, so no calibrated efficiency
		assert.Len(t, results, 1)
		val := results[time.Date(2024, 2, 1, 12, 0, 0, 0, time.UTC).Unix()]
		assert.Equal(t, 0.0, val.SolarKWH)
	})

	t.Run("zero irradiance produces zero solar", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC), GTI: 0, TemperatureC: 25},
				},
			},
		}
		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		val13 := results[time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC).Unix()]
		assert.Equal(t, 0.0, val13.SolarKWH, "zero irradiance should produce zero solar")
	})

	t.Run("invalid timezone falls back to UTC", func(t *testing.T) {
		badLoc := types.SiteLocation{}
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}
		weather := []types.Weather{
			{
				TimeLocation: "Invalid/Timezone",
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
				},
			},
		}
		// Should not panic, just fall back to UTC
		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, badLoc)
		assert.NotEmpty(t, results)
	})

	t.Run("1h projection with DNI and DHI", func(t *testing.T) {
		// Use a summer afternoon hour where sun is well above the horizon
		// June 21 at 18:00 UTC = ~1PM CDT (good solar production)
		calibHour := time.Date(2024, 6, 21, 18, 0, 0, 0, time.UTC)
		forecastHour := time.Date(2024, 6, 21, 19, 0, 0, 0, time.UTC)

		history := []types.EnergyStats{
			{TSHourStart: calibHour, SolarKWH: 8.0, GridExportKWH: 5.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: calibHour, DNI: 700, DHI: 150, TemperatureC: 30},
					{TSHourStart: forecastHour, DNI: 700, DHI: 150, TemperatureC: 30},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		assert.NotEmpty(t, results)

		// Both hours have same DNI/DHI/temp but different sun positions, so
		// GTI will differ (sun angle changes). The calibration hour and forecast hour
		// may have slightly different projected values due to the sun position change.
		valCalib := results[calibHour.Unix()]
		valForecast := results[forecastHour.Unix()]

		assert.Greater(t, valCalib.SolarKWH, 0.0, "calibration hour should have positive solar")
		assert.Greater(t, valForecast.SolarKWH, 0.0, "forecast hour should have positive solar")
		assert.Greater(t, valCalib.Irradiance, 0.0, "GTI should be positive during daytime")
		assert.Greater(t, valForecast.Irradiance, 0.0, "GTI should be positive during daytime")
	})

	t.Run("1h night hours produce zero", func(t *testing.T) {
		// Calibrate with a daytime hour, forecast a night hour
		calibHour := time.Date(2024, 6, 21, 18, 0, 0, 0, time.UTC)
		nightHour := time.Date(2024, 6, 22, 6, 0, 0, 0, time.UTC) // midnight CDT

		history := []types.EnergyStats{
			{TSHourStart: calibHour, SolarKWH: 8.0, GridExportKWH: 5.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: calibHour, DNI: 700, DHI: 150, TemperatureC: 30},
					{TSHourStart: nightHour, DNI: 0, DHI: 0, TemperatureC: 20},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		valNight := results[nightHour.Unix()]
		assert.Equal(t, 0.0, valNight.SolarKWH, "night should produce zero solar")
	})

	calcTestHourlyGTI := func(ts time.Time, dni, dhi, tilt, az float64) float64 {
		vecs, _ := calculateHourlySlotVectors(ts, loc.Latitude, loc.Longitude)
		return calculateHourlyGTIFromVec(dni, dhi, vecs, tilt, az)
	}

	t.Run("auto detect azimuth: East panels", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 10; d++ {
			day := base.AddDate(0, 0, d)
			for h := 8; h <= 16; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, 90.0) // East physical layout

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      gti * 0.0015 * tempFactor,
					GridExportKWH: 1.0,
				})
			}
		}

		// Add one forecast hour
		forecastHour := base.AddDate(0, 0, 10).Add(12 * time.Hour) // noon on Day 11
		weatherHours = append(weatherHours, types.HourlyWeather{
			TSHourStart:  forecastHour,
			DNI:          800.0,
			DHI:          100.0,
			TemperatureC: 25.0,
		})

		weather := []types.Weather{{ForecastHours: weatherHours}}

		results, _ := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 10), history, weather, loc)
		wsForecast := results[forecastHour.Unix()]

		expectedGTI := calcTestHourlyGTI(forecastHour, 800.0, 100.0, 25.0, 90.0) // should match East GTI

		if assert.Greater(t, wsForecast.Irradiance, 0.0) {
			assert.InDelta(t, expectedGTI, wsForecast.Irradiance, 0.1)
		}
	})

	t.Run("auto detect azimuth: West panels", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 10; d++ {
			day := base.AddDate(0, 0, d)
			for h := 8; h <= 16; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, 270.0) // West physical layout

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      gti * 0.0015 * tempFactor,
					GridExportKWH: 1.0,
				})
			}
		}

		forecastHour := base.AddDate(0, 0, 10).Add(14 * time.Hour) // 2PM on Day 11
		weatherHours = append(weatherHours, types.HourlyWeather{
			TSHourStart:  forecastHour,
			DNI:          800.0,
			DHI:          100.0,
			TemperatureC: 25.0,
		})

		weather := []types.Weather{{ForecastHours: weatherHours}}

		results, _ := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 10), history, weather, loc)
		wsForecast := results[forecastHour.Unix()]

		expectedGTI := calcTestHourlyGTI(forecastHour, 800.0, 100.0, 25.0, 270.0)

		if assert.Greater(t, wsForecast.Irradiance, 0.0) {
			assert.InDelta(t, expectedGTI, wsForecast.Irradiance, 0.1)
		}
	})

	t.Run("auto detect azimuth: South panels", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 10; d++ {
			day := base.AddDate(0, 0, d)
			for h := 8; h <= 16; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, 180.0) // South physical layout

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      gti * 0.0015 * tempFactor,
					GridExportKWH: 1.0,
				})
			}
		}

		forecastHour := base.AddDate(0, 0, 10).Add(12 * time.Hour)
		weatherHours = append(weatherHours, types.HourlyWeather{
			TSHourStart:  forecastHour,
			DNI:          800.0,
			DHI:          100.0,
			TemperatureC: 25.0,
		})

		weather := []types.Weather{{ForecastHours: weatherHours}}

		results, _ := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 10), history, weather, loc)
		wsForecast := results[forecastHour.Unix()]

		expectedGTI := calcTestHourlyGTI(forecastHour, 800.0, 100.0, 25.0, 180.0)

		if assert.Greater(t, wsForecast.Irradiance, 0.0) {
			assert.InDelta(t, expectedGTI, wsForecast.Irradiance, 0.1)
		}
	})

	t.Run("auto detect azimuth: Southeast (135) panels when South beats East and West", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		base := time.Date(2024, 9, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 10; d++ {
			day := base.AddDate(0, 0, d)
			for h := 13; h <= 22; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, 135.0) // Southeast physical layout

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      gti * 0.0015 * tempFactor,
					GridExportKWH: 1.0,
				})
			}
		}

		forecastHour := base.AddDate(0, 0, 10).Add(17 * time.Hour)
		weatherHours = append(weatherHours, types.HourlyWeather{
			TSHourStart:  forecastHour,
			DNI:          800.0,
			DHI:          100.0,
			TemperatureC: 25.0,
		})

		weather := []types.Weather{{ForecastHours: weatherHours}}
		_, params := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 10), history, weather, loc)
		assert.Equal(t, 135.0, params.PanelAzimuth)
		assert.Equal(t, 25.0, params.PanelTilt)
	})

	t.Run("auto detect azimuth: Southwest (225) panels when South beats East and West", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		base := time.Date(2024, 9, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 10; d++ {
			day := base.AddDate(0, 0, d)
			for h := 13; h <= 22; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, 225.0) // Southwest physical layout

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      gti * 0.0015 * tempFactor,
					GridExportKWH: 1.0,
				})
			}
		}

		forecastHour := base.AddDate(0, 0, 10).Add(19 * time.Hour)
		weatherHours = append(weatherHours, types.HourlyWeather{
			TSHourStart:  forecastHour,
			DNI:          800.0,
			DHI:          100.0,
			TemperatureC: 25.0,
		})

		weather := []types.Weather{{ForecastHours: weatherHours}}
		_, params := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 10), history, weather, loc)
		assert.Equal(t, 225.0, params.PanelAzimuth)
		assert.Equal(t, 25.0, params.PanelTilt)
	})

	t.Run("auto detect layout: ignores afternoon DC-coupled home-load-matching curtailment when SOC < 98%", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		base := time.Date(2024, 9, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 10; d++ {
			day := base.AddDate(0, 0, d)
			for h := 13; h <= 22; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, 180.0) // True South layout

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035
				unconstrainedSolar := gti * 0.0080 * tempFactor

				// On days 2..9 (8 of 10 days, leaving only 2 unconstrained afternoons < 3) during afternoon
				// hours 19..21 UTC (2-4 PM CDT), simulate DC-coupled home-load-matching curtailment where
				// battery is held at 90% SOC and export is disabled.
				if d >= 2 && h >= 19 && h <= 21 {
					history = append(history, types.EnergyStats{
						TSHourStart:       ts,
						SolarKWH:          1.2,
						HomeKWH:           1.15,
						GridExportKWH:     0.0,
						GridImportKWH:     0.0,
						BatteryChargedKWH: 0.05,
						BatteryUsedKWH:    0.0,
						MaxBatterySOC:     90.0,
					})
				} else {
					history = append(history, types.EnergyStats{
						TSHourStart:   ts,
						SolarKWH:      unconstrainedSolar,
						HomeKWH:       1.0,
						GridExportKWH: max(0.5, unconstrainedSolar-1.0),
						MaxBatterySOC: 60.0,
					})
				}
			}
		}

		forecastHour := base.AddDate(0, 0, 10).Add(20 * time.Hour)
		weatherHours = append(weatherHours, types.HourlyWeather{
			TSHourStart:  forecastHour,
			DNI:          800.0,
			DHI:          100.0,
			TemperatureC: 25.0,
		})

		weather := []types.Weather{{ForecastHours: weatherHours}}
		results, params := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 10), history, weather, loc)
		// Afternoon DC-curtailed hours should not skew orientation away from South (180) toward East/SE
		assert.InDelta(t, 180.0, params.PanelAzimuth, 5.0)
		assert.InDelta(t, 0.0080, params.AverageSolarEfficiency, 0.0005)
		// Forecast for 20:00 UTC should reflect unconstrained generation (~5-6 kWh), not the 1.2 kWh throttled home load
		assert.Greater(t, results[forecastHour.Unix()].SolarKWH, 4.0)
	})

	t.Run("auto detect layout: ignores afternoon DC-coupled curtailment when cloud cover >= 80% and hw.GTI is 0 but horizGTI >= 300", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		base := time.Date(2024, 9, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 10; d++ {
			day := base.AddDate(0, 0, d)
			for h := 13; h <= 22; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, 180.0) // True South layout

				cloudCover := 10.0
				if d >= 2 && h >= 19 && h <= 21 {
					// Simulate Open-Meteo where CloudCoverPercent >= 80% and hw.GTI is 0.0,
					// while DNI/DHI yield horizGTI >= 300 W/m².
					cloudCover = 85.0
				}
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:       ts,
					DNI:               800.0,
					DHI:               100.0,
					GTI:               0.0,
					CloudCoverPercent: cloudCover,
					TemperatureC:      25.0,
				})

				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035
				unconstrainedSolar := gti * 0.0080 * tempFactor

				if d >= 2 && h >= 19 && h <= 21 {
					history = append(history, types.EnergyStats{
						TSHourStart:       ts,
						SolarKWH:          1.2,
						HomeKWH:           1.15,
						GridExportKWH:     0.0,
						GridImportKWH:     0.0,
						BatteryChargedKWH: 0.05,
						BatteryUsedKWH:    0.0,
						MaxBatterySOC:     90.0,
					})
				} else {
					history = append(history, types.EnergyStats{
						TSHourStart:   ts,
						SolarKWH:      unconstrainedSolar,
						HomeKWH:       1.0,
						GridExportKWH: max(0.5, unconstrainedSolar-1.0),
						MaxBatterySOC: 60.0,
					})
				}
			}
		}

		forecastHour := base.AddDate(0, 0, 10).Add(20 * time.Hour)
		weatherHours = append(weatherHours, types.HourlyWeather{
			TSHourStart:  forecastHour,
			DNI:          800.0,
			DHI:          100.0,
			TemperatureC: 25.0,
		})

		weather := []types.Weather{{ForecastHours: weatherHours}}
		results, params := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 10), history, weather, loc)
		// Afternoon DC-curtailed hours with horizGTI >= 300 must still be dropped from evalHours
		// even when CloudCoverPercent >= 80% and hw.GTI == 0.0.
		assert.InDelta(t, 180.0, params.PanelAzimuth, 5.0)
		assert.InDelta(t, 0.0080, params.AverageSolarEfficiency, 0.0005)
		assert.Greater(t, results[forecastHour.Unix()].SolarKWH, 4.0)
	})

	t.Run("4-point intra-hour GTI blending at sunrise", func(t *testing.T) {
		// 1. On June 21 in Chicago (41.8781, -87.6298), sunrise is around 10:15 UTC (5:15 AM CDT).
		// During the 10:00 UTC hour, +7m30s (10:07:30 UTC) is below horizon while +22m30s, +37m30s, +52m30s
		// are above horizon, so the 4-point blend differs from a single :30 midpoint calculation.
		sunriseHour := time.Date(2024, 6, 21, 10, 0, 0, 0, time.UTC)
		noonHour := time.Date(2024, 6, 21, 18, 0, 0, 0, time.UTC)

		// 2. On Nov 15 in Chicago, sunrise is around 12:42 UTC (6:42 AM CST).
		// At the :30 midpoint (12:30 UTC), the sun is still below the horizon (elevation < 0 -> single-point GTI = 0),
		// whereas at +52m30s (12:52:30 UTC) the sun is above the horizon, so 4-point blending captures positive GTI.
		lateSunriseHour := time.Date(2024, 11, 15, 12, 0, 0, 0, time.UTC)

		history := []types.EnergyStats{
			{TSHourStart: noonHour, SolarKWH: 8.0, GridExportKWH: 5.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: noonHour, DNI: 800, DHI: 100, TemperatureC: 25},
					{TSHourStart: sunriseHour, DNI: 200, DHI: 50, TemperatureC: 20},
					{TSHourStart: lateSunriseHour, DNI: 150, DHI: 40, TemperatureC: 10},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		wsSunrise := results[sunriseHour.Unix()]

		elMid, azMid := calculateSunPosition(sunriseHour.Add(30*time.Minute), loc.Latitude, loc.Longitude)
		midpointGTI := calculateGTI(200.0, 50.0, elMid, azMid, 25.0, 180.0)
		expectedBlend := calcTestHourlyGTI(sunriseHour, 200.0, 50.0, 25.0, 180.0)
		assert.Greater(t, wsSunrise.Irradiance, 0.0)
		assert.InDelta(t, expectedBlend, wsSunrise.Irradiance, 0.01)
		assert.Greater(t, math.Abs(midpointGTI-wsSunrise.Irradiance), 1.0, "4-point sunrise blend must differ from single :30 midpoint")

		elLateMid, _ := calculateSunPosition(lateSunriseHour.Add(30*time.Minute), loc.Latitude, loc.Longitude)
		assert.LessOrEqual(t, elLateMid, 0.0, "sun must be below horizon at :30 midpoint of lateSunriseHour")
		wsLateSunrise := results[lateSunriseHour.Unix()]
		assert.Greater(t, wsLateSunrise.Irradiance, 0.0, "4-point blend must capture late-hour sunrise even when :30 midpoint is below horizon")
		assert.Greater(t, wsLateSunrise.SolarKWH, 0.0)
	})

	t.Run("auto detect layout: Flat panels", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 10; d++ {
			day := base.AddDate(0, 0, d)
			for h := 8; h <= 16; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 0.0, 0.0) // Flat physical layout

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      gti * 0.0015 * tempFactor,
					GridExportKWH: 1.0,
				})
			}
		}

		forecastHour := base.AddDate(0, 0, 10).Add(12 * time.Hour)
		weatherHours = append(weatherHours, types.HourlyWeather{
			TSHourStart:  forecastHour,
			DNI:          800.0,
			DHI:          100.0,
			TemperatureC: 25.0,
		})

		weather := []types.Weather{{ForecastHours: weatherHours}}

		results, params := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 10), history, weather, loc)
		assert.Equal(t, 0.0, params.PanelTilt)
		assert.Equal(t, 180.0, params.PanelAzimuth)
		assert.Greater(t, params.AverageSolarEfficiency, 0.0)
		wsForecast := results[forecastHour.Unix()]

		expectedGTI := calcTestHourlyGTI(forecastHour, 800.0, 100.0, 0.0, 0.0) // flat layout expected

		if assert.Greater(t, wsForecast.Irradiance, 0.0) {
			assert.InDelta(t, expectedGTI, wsForecast.Irradiance, 0.1)
		}
	})

	t.Run("auto detect layout: East-West Split 50/50", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 10; d++ {
			day := base.AddDate(0, 0, d)
			for h := 8; h <= 16; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)

				// Generate telemetry for a sloped East-West Split array (tilt 25)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, -0.5)

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      gti * 0.0015 * tempFactor,
					GridExportKWH: 1.0,
				})
			}
		}

		forecastHour := base.AddDate(0, 0, 10).Add(12 * time.Hour)
		weatherHours = append(weatherHours, types.HourlyWeather{
			TSHourStart:  forecastHour,
			DNI:          800.0,
			DHI:          100.0,
			TemperatureC: 25.0,
		})

		weather := []types.Weather{{ForecastHours: weatherHours}}

		results, params := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 10), history, weather, loc)
		assert.Equal(t, 25.0, params.PanelTilt)
		assert.Equal(t, -0.5, params.PanelAzimuth)
		assert.Greater(t, params.AverageSolarEfficiency, 0.0)
		wsForecast := results[forecastHour.Unix()]

		expectedGTI := calcTestHourlyGTI(forecastHour, 800.0, 100.0, 25.0, -0.5)

		if assert.Greater(t, wsForecast.Irradiance, 0.0) {
			assert.InDelta(t, expectedGTI, wsForecast.Irradiance, 0.1)
		}
	})

	t.Run("auto detect layout: East-West Split 30/70", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 10; d++ {
			day := base.AddDate(0, 0, d)
			for h := 8; h <= 16; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)

				// Generate telemetry for a sloped 30/70 East-West Split array (tilt 25)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, -0.3)

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      gti * 0.0015 * tempFactor,
					GridExportKWH: 1.0,
				})
			}
		}

		forecastHour := base.AddDate(0, 0, 10).Add(12 * time.Hour)
		weatherHours = append(weatherHours, types.HourlyWeather{
			TSHourStart:  forecastHour,
			DNI:          800.0,
			DHI:          100.0,
			TemperatureC: 25.0,
		})

		weather := []types.Weather{{ForecastHours: weatherHours}}

		results, params := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 10), history, weather, loc)
		assert.Equal(t, 25.0, params.PanelTilt)
		assert.Equal(t, -0.3, params.PanelAzimuth)
		assert.Greater(t, params.AverageSolarEfficiency, 0.0)
		wsForecast := results[forecastHour.Unix()]

		expectedGTI := calcTestHourlyGTI(forecastHour, 800.0, 100.0, 25.0, -0.3)

		if assert.Greater(t, wsForecast.Irradiance, 0.0) {
			assert.InDelta(t, expectedGTI, wsForecast.Irradiance, 0.1)
		}
	})

	t.Run("auto detect layout: East-West Split 70/30", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 10; d++ {
			day := base.AddDate(0, 0, d)
			for h := 8; h <= 16; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)

				// Generate telemetry for a sloped 70/30 East-West Split array (tilt 25)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, -0.7)

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      gti * 0.0015 * tempFactor,
					GridExportKWH: 1.0,
				})
			}
		}

		forecastHour := base.AddDate(0, 0, 10).Add(12 * time.Hour)
		weatherHours = append(weatherHours, types.HourlyWeather{
			TSHourStart:  forecastHour,
			DNI:          800.0,
			DHI:          100.0,
			TemperatureC: 25.0,
		})

		weather := []types.Weather{{ForecastHours: weatherHours}}

		results, params := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 10), history, weather, loc)
		assert.Equal(t, 25.0, params.PanelTilt)
		assert.Equal(t, -0.7, params.PanelAzimuth)
		assert.Greater(t, params.AverageSolarEfficiency, 0.0)
		wsForecast := results[forecastHour.Unix()]

		expectedGTI := calcTestHourlyGTI(forecastHour, 800.0, 100.0, 25.0, -0.7)

		if assert.Greater(t, wsForecast.Irradiance, 0.0) {
			assert.InDelta(t, expectedGTI, wsForecast.Irradiance, 0.1)
		}
	})

	t.Run("simulation params", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
				},
			},
		}

		results, params := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		assert.NotEmpty(t, results)
		assert.Equal(t, 25.0, params.PanelTilt)
		assert.Equal(t, 180.0, params.PanelAzimuth)
		assert.Greater(t, params.AverageSolarEfficiency, 0.0)
	})

	t.Run("duplicate weather timestamps keep latest entry", func(t *testing.T) {
		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		var cleanHours []types.HourlyWeather
		var dupHours []types.HourlyWeather
		var history []types.EnergyStats

		for d := 0; d < 6; d++ {
			day := base.AddDate(0, 0, d)
			for h := 13; h <= 20; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 750.0, 110.0, 25.0, 180.0)
				tCell := 24.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035

				latestHW := types.HourlyWeather{
					TSHourStart:       ts,
					DNI:               750.0,
					DHI:               110.0,
					GTI:               gti,
					TemperatureC:      24.0,
					CloudCoverPercent: 15.0,
				}
				// Prepend stale duplicate weather entry that must be overwritten by latestHW
				dupHours = append(dupHours, types.HourlyWeather{
					TSHourStart:       ts,
					DNI:               200.0,
					DHI:               50.0,
					GTI:               150.0,
					TemperatureC:      38.0,
					SnowDepthCM:       3.0,
					CloudCoverPercent: 90.0,
				}, latestHW)
				cleanHours = append(cleanHours, latestHW)

				if d < 5 {
					history = append(history, types.EnergyStats{
						TSHourStart:   ts,
						SolarKWH:      gti * 0.0080 * tempFactor,
						GridExportKWH: 2.0,
					})
				}
			}
		}

		now := base.AddDate(0, 0, 5).Add(12 * time.Hour)
		wantRes, wantParams := CalculateWeatherSolar(ctx, now, history, []types.Weather{{ForecastHours: cleanHours}}, loc)
		gotRes, gotParams := CalculateWeatherSolar(ctx, now, history, []types.Weather{{ForecastHours: dupHours}}, loc)

		assert.Equal(t, wantParams, gotParams)
		assert.Equal(t, wantRes, gotRes)
	})

	t.Run("unsorted and duplicate history timestamps match deduplicated history", func(t *testing.T) {
		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		var weatherHours []types.HourlyWeather
		var cleanHistory []types.EnergyStats
		var messyHistory []types.EnergyStats

		for d := 0; d < 6; d++ {
			day := base.AddDate(0, 0, d)
			for h := 13; h <= 20; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, 225.0)
				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				if d < 5 {
					st := types.EnergyStats{
						TSHourStart:   ts,
						SolarKWH:      gti * 0.0075 * tempFactor,
						GridExportKWH: 2.5,
					}
					cleanHistory = append(cleanHistory, st)
					// Insert an earlier duplicate with lower SolarKWH<=0.5 so evalHours is unaffected
					// while statsByHour must keep the later entry `st`.
					messyHistory = append(messyHistory, types.EnergyStats{
						TSHourStart:   ts,
						SolarKWH:      0.20,
						GridExportKWH: 0.20,
					}, st)
				}
			}
		}
		// Swap two days in messyHistory so timestamps are non-monotonic while keeping equal-ts order intact
		mid := len(messyHistory) / 2
		reordered := append([]types.EnergyStats{}, messyHistory[mid:]...)
		reordered = append(reordered, messyHistory[:mid]...)

		now := base.AddDate(0, 0, 5).Add(12 * time.Hour)
		weather := []types.Weather{{ForecastHours: weatherHours}}
		wantRes, wantParams := CalculateWeatherSolar(ctx, now, cleanHistory, weather, loc)
		gotRes, gotParams := CalculateWeatherSolar(ctx, now, reordered, weather, loc)

		assert.Equal(t, wantParams.PanelAzimuth, gotParams.PanelAzimuth)
		assert.Equal(t, wantParams.PanelTilt, gotParams.PanelTilt)
		assert.InDelta(t, wantParams.AverageSolarEfficiency, gotParams.AverageSolarEfficiency, 1e-12)
		if assert.Len(t, gotRes, len(wantRes)) {
			for ts, wantWS := range wantRes {
				assert.InDelta(t, wantWS.SolarKWH, gotRes[ts].SolarKWH, 1e-12)
				assert.Equal(t, wantWS.Irradiance, gotRes[ts].Irradiance)
			}
		}
	})

	t.Run("duplicate history timestamps with stale daylight values are deduplicated in evalHours", func(t *testing.T) {
		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		var weatherHours []types.HourlyWeather
		var cleanHistory []types.EnergyStats
		var dupHistory []types.EnergyStats

		for d := 0; d < 6; d++ {
			day := base.AddDate(0, 0, d)
			for h := 13; h <= 22; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, 270.0) // True West layout
				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})

				if d < 5 {
					st := types.EnergyStats{
						TSHourStart:   ts,
						SolarKWH:      gti * 0.0075 * tempFactor,
						GridExportKWH: 2.5,
					}
					cleanHistory = append(cleanHistory, st)
					// Insert earlier stale duplicates with >0.5 kWh heavily skewed toward East
					// so that retaining them in evalHours would skew azimuth selection and overflow
					// unconstrainedScratch.byHour capacity.
					staleSolar := 0.8
					if h <= 16 {
						staleSolar = 4.5
					}
					dupHistory = append(dupHistory,
						types.EnergyStats{
							TSHourStart:   ts,
							SolarKWH:      staleSolar,
							GridExportKWH: 2.5,
						},
						types.EnergyStats{
							TSHourStart:   ts,
							SolarKWH:      staleSolar,
							GridExportKWH: 2.5,
						},
						st,
					)
				}
			}
		}

		now := base.AddDate(0, 0, 5).Add(12 * time.Hour)
		weather := []types.Weather{{ForecastHours: weatherHours}}
		wantRes, wantParams := CalculateWeatherSolar(ctx, now, cleanHistory, weather, loc)
		gotRes, gotParams := CalculateWeatherSolar(ctx, now, dupHistory, weather, loc)

		assert.Equal(t, wantParams.PanelAzimuth, gotParams.PanelAzimuth)
		assert.Equal(t, wantParams.PanelTilt, gotParams.PanelTilt)
		assert.InDelta(t, wantParams.AverageSolarEfficiency, gotParams.AverageSolarEfficiency, 1e-12)
		if assert.Len(t, gotRes, len(wantRes)) {
			for ts, wantWS := range wantRes {
				assert.InDelta(t, wantWS.SolarKWH, gotRes[ts].SolarKWH, 1e-12)
				assert.Equal(t, wantWS.Irradiance, gotRes[ts].Irradiance)
			}
		}
	})

	t.Run("intraday recalibration with prior-day orientation lock and current-hour exclusion", func(t *testing.T) {
		timeLoc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		baseLocal := time.Date(2024, 6, 10, 0, 0, 0, 0, timeLoc)
		var weatherHours []types.HourlyWeather
		var history []types.EnergyStats

		// 5 prior days (40 daylight hours >= 10) clearly matching South (180°) with eff 0.0080
		for d := 0; d < 5; d++ {
			day := baseLocal.AddDate(0, 0, d)
			for h := 8; h <= 16; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, 180.0)
				tCell := 25.0 + (gti/800.0)*(45.0-20.0)
				tempFactor := 1.0 - (tCell-25.0)*0.0035

				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					DNI:          800.0,
					DHI:          100.0,
					TemperatureC: 25.0,
				})
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      gti * 0.0080 * tempFactor,
					GridExportKWH: 3.0,
				})
			}
		}

		// Today (day 5) at 14:00 local time: morning hours 8..13 had higher actual solar (eff 0.0095),
		// and current hour 14:00 has bogus partial/spike telemetry that must be excluded.
		today := baseLocal.AddDate(0, 0, 5)
		now := today.Add(14 * time.Hour)
		for h := 8; h <= 16; h++ {
			ts := today.Add(time.Duration(h) * time.Hour)
			gti := calcTestHourlyGTI(ts, 800.0, 100.0, 25.0, 180.0)
			tCell := 25.0 + (gti/800.0)*(45.0-20.0)
			tempFactor := 1.0 - (tCell-25.0)*0.0035

			weatherHours = append(weatherHours, types.HourlyWeather{
				TSHourStart:  ts,
				DNI:          800.0,
				DHI:          100.0,
				TemperatureC: 25.0,
			})
			if h < 14 {
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      gti * 0.0095 * tempFactor,
					GridExportKWH: 3.0,
				})
			} else if h == 14 {
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      99.0,
					GridExportKWH: 50.0,
				})
			}
		}

		priorOnlyHistory := history[:5*9]
		weather := []types.Weather{{ForecastHours: weatherHours}}
		resPriorOnly, paramsPriorOnly := CalculateWeatherSolar(ctx, now, priorOnlyHistory, weather, loc)
		resWithToday, paramsWithToday := CalculateWeatherSolar(ctx, now, history, weather, loc)

		// Orientation stays locked on prior completed days (180° South), while intraday recalibration
		// incorporates today's completed morning hours (raising efficiency above prior-only) and ignores 14:00.
		assert.Equal(t, 180.0, paramsPriorOnly.PanelAzimuth)
		assert.Equal(t, 180.0, paramsWithToday.PanelAzimuth)
		assert.Greater(t, paramsWithToday.AverageSolarEfficiency, paramsPriorOnly.AverageSolarEfficiency)
		ts11 := today.Add(11 * time.Hour).Unix()
		ts14 := today.Add(14 * time.Hour).Unix()
		assert.Greater(t, resWithToday[ts11].SolarKWH, resPriorOnly[ts11].SolarKWH)
		assert.Less(t, resWithToday[ts14].SolarKWH, 20.0)
	})
}

func TestCalculateSmoothedSolar(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2024, 1, 2, 12, 0, 0, 0, time.UTC)
	settings := types.Settings{SolarBellCurveMultiplier: 1.0}

	t.Run("averaging and smoothing", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 11, 0, 0, 0, time.UTC), SolarKWH: 2.0, GridExportKWH: 2.0},
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 5.0, GridExportKWH: 5.0},
			{TSHourStart: time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 10.0},
			{TSHourStart: time.Date(2024, 1, 1, 14, 0, 0, 0, time.UTC), SolarKWH: 5.0, GridExportKWH: 5.0},
			{TSHourStart: time.Date(2024, 1, 1, 15, 0, 0, 0, time.UTC), SolarKWH: 2.0, GridExportKWH: 2.0},
		}

		results := CalculateSmoothedSolar(ctx, now, history, settings)
		// Should have daylight from 11 to 15. mu = 11 + 5/2 = 13.5.
		assert.InDelta(t, 10.0, results[13], 0.1)
		// 12 and 15 should be roughly similar (symmetric around 13.5)
		assert.InDelta(t, results[12], results[15], 0.5)
	})

	t.Run("no solar data", func(t *testing.T) {
		history := []types.EnergyStats{}
		results := CalculateSmoothedSolar(ctx, now, history, settings)
		assert.Empty(t, results)
	})

	t.Run("bell curve disabled", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 5.0, GridExportKWH: 5.0},
			{TSHourStart: time.Date(2024, 1, 2, 12, 0, 0, 0, time.UTC), SolarKWH: 15.0, GridExportKWH: 15.0},
		}
		// Multiplier 0 means no adjustment, just simple averages
		s := types.Settings{SolarBellCurveMultiplier: 0}
		results := CalculateSmoothedSolar(ctx, now, history, s)
		assert.Equal(t, 10.0, results[12])
		assert.Len(t, results, 1) // only hour 12
	})

	t.Run("curtailed history ignored for curve fitting", func(t *testing.T) {
		history := []types.EnergyStats{
			// Hour 12: normally good, but battery full and no export -> curtailed.
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 2.0, GridExportKWH: 0.0, MaxBatterySOC: 100},
			// Hour 13: good data
			{TSHourStart: time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0, MaxBatterySOC: 100},
			// Adding more hours to establish a range
			{TSHourStart: time.Date(2024, 1, 1, 11, 0, 0, 0, time.UTC), SolarKWH: 5.0, GridExportKWH: 5.0},
			{TSHourStart: time.Date(2024, 1, 1, 14, 0, 0, 0, time.UTC), SolarKWH: 5.0, GridExportKWH: 5.0},
		}
		// The average for 12 is 2.0, but for fitting the peak, it should ignore 12 and use 13 as the best hour.
		results := CalculateSmoothedSolar(ctx, now, history, settings)

		// It should boost hour 12 because the curve is anchored around hour 13 with peak ~10.0
		assert.Greater(t, results[12], 2.0, "Should have boosted curtailed hour")
	})
}

func TestSolarCalculations(t *testing.T) {
	t.Run("sun position Chicago", func(t *testing.T) {
		tm := time.Date(2024, 6, 21, 12, 0, 0, 0, time.UTC)
		el, az := calculateSunPosition(tm, 41.8781, -87.6298)
		assert.Greater(t, el, 0.0)
		assert.GreaterOrEqual(t, az, 0.0)
		assert.Less(t, az, 360.0)
	})

	t.Run("angle of incidence horizontal", func(t *testing.T) {
		// If array is horizontal (tilt = 0), AOI should be the zenith angle (90 - elevation)
		aoi := calculateAngleOfIncidence(60.0, 180.0, 0.0, 180.0)
		assert.InDelta(t, 30.0*math.Pi/180.0, aoi, 0.001)
	})

	t.Run("GTI horizontal", func(t *testing.T) {
		// At elevation = 90, tilt = 0, DNI = 800, DHI = 100, GTI should be DNI * cos(0) + DHI = 900
		gti := calculateGTI(800.0, 100.0, 90.0, 180.0, 0.0, 180.0)
		assert.InDelta(t, 900.0, gti, 0.1)
	})

	t.Run("weather solar 1h basic", func(t *testing.T) {
		ctx := context.Background()
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 18, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}
		weather := []types.Weather{
			{
				TSDayStart: time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC),
				Latitude:   41.8781,
				Longitude:  -87.6298,
				ForecastHours: []types.HourlyWeather{
					{
						TSHourStart:  time.Date(2024, 1, 1, 18, 0, 0, 0, time.UTC),
						DNI:          800,
						DHI:          100,
						TemperatureC: 25,
					},
					{TSHourStart: time.Date(2024, 1, 1, 19, 0, 0, 0, time.UTC), DNI: 400, DHI: 50, TemperatureC: 25},
				},
			},
		}
		loc := types.SiteLocation{
			Latitude:  41.8781,
			Longitude: -87.6298,
		}

		res1h, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		assert.NotEmpty(t, res1h)
	})
}

func TestInterpolateHourlyEfficiencies(t *testing.T) {
	t.Run("empty validHours", func(t *testing.T) {
		valid := make(map[int]float64)
		res := interpolateHourlyEfficiencies(valid)
		var expected [24]float64
		assert.Equal(t, expected, res)
	})

	t.Run("single valid hour circular behavior", func(t *testing.T) {
		valid := map[int]float64{12: 0.15}
		res := interpolateHourlyEfficiencies(valid)
		for h := 0; h < 24; h++ {
			assert.InDelta(t, 0.15, res[h], 0.001)
		}
	})

	t.Run("linear interpolation circular boundary", func(t *testing.T) {
		// Valid at 22 and 2
		valid := map[int]float64{22: 0.10, 2: 0.20}
		res := interpolateHourlyEfficiencies(valid)
		// Distance from 22 to 2 is 4 hours (22 -> 23 -> 0 -> 1 -> 2)
		// Hour 0 is exactly in the middle, so it should be 0.15
		assert.InDelta(t, 0.15, res[0], 0.001)
		// Hour 23 is closer to 22: should be 0.125
		assert.InDelta(t, 0.125, res[23], 0.001)
		// Hour 1 is closer to 2: should be 0.175
		assert.InDelta(t, 0.175, res[1], 0.001)
	})
}

func TestHourlyScaleFactorCalibration(t *testing.T) {
	ctx := context.Background()
	loc := types.SiteLocation{}

	t.Run("hourly shading learned and interpolated", func(t *testing.T) {
		// We provide 5 days of history for hours 10, 11, 12, 13, 14, 15
		// Hour 12 has shading on all days: actual solar is 40% of normal
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		baseDate := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
		// Create 5 days of data
		for d := 0; d < 5; d++ {
			day := baseDate.AddDate(0, 0, d)
			for h := 10; h <= 16; h++ { // Include 16 in forecast
				ts := day.Add(time.Duration(h) * time.Hour)
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart: ts,
					GTI:         1000.0,
				})

				if h <= 15 { // Only put 10..15 in history
					var actualSolar float64
					switch h {
					case 10:
						actualSolar = 10.0
					case 11:
						actualSolar = 12.0
					case 12:
						actualSolar = 6.0 // shaded
					case 13:
						actualSolar = 14.0
					case 14:
						actualSolar = 13.0
					case 15:
						actualSolar = 11.0
					}
					history = append(history, types.EnergyStats{
						TSHourStart:   ts,
						SolarKWH:      actualSolar,
						GridExportKWH: 1.0,
					})
				}
			}
		}

		weather := []types.Weather{
			{
				ForecastHours: weatherHours,
			},
		}

		res, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		val11 := res[baseDate.Add(11*time.Hour).Unix()]
		val12 := res[baseDate.Add(12*time.Hour).Unix()]
		val16 := res[baseDate.Add(16*time.Hour).Unix()]

		assert.InDelta(t, 12.0, val11.SolarKWH, 0.5)
		assert.InDelta(t, 6.0, val12.SolarKWH, 0.5)
		assert.InDelta(t, 11.0, val16.SolarKWH, 0.5)
	})

	t.Run("fallback to staticEff when < 4 valid hours", func(t *testing.T) {
		// We provide 5 days of history for ONLY 3 hours: 11, 12, 13
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		baseDate := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
		for d := 0; d < 5; d++ {
			day := baseDate.AddDate(0, 0, d)
			for h := 11; h <= 13; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart: ts,
					GTI:         1000.0,
				})

				var actualSolar float64
				switch h {
				case 11:
					actualSolar = 12.0
				case 12:
					actualSolar = 13.0
				case 13:
					actualSolar = 14.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      actualSolar,
					GridExportKWH: 1.0,
				})
			}
			// Add a forecast-only hour 16 (no history, and outside adjacent ±2h window)
			weatherHours = append(weatherHours, types.HourlyWeather{
				TSHourStart: day.Add(16 * time.Hour),
				GTI:         1000.0,
			})
		}

		weather := []types.Weather{
			{
				ForecastHours: weatherHours,
			},
		}

		res, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		// Since we only had 3 valid hours, Stage 3 falls back to staticEff for all hours.
		// staticEff is based on daily total:
		// Daily actual = 12 + 13 + 14 = 39.0
		// Daily theoretical = 1000 * 0.978125 * 3 = 2934.375
		// staticEff = 39.0 / 2934.375 = 0.013291
		// For hour 16, expected solar = 1000 * 0.013291 * 0.978125 = 13.0
		val16 := res[baseDate.Add(16*time.Hour).Unix()]
		assert.InDelta(t, 13.0, val16.SolarKWH, 0.5)
	})

	t.Run("outlier hour (noisy) thrown away and interpolated", func(t *testing.T) {
		// We have 5 days of history for hours 10, 11, 12, 13, 14, 15.
		// Hour 12 has extremely noisy data: [15.0, 1.0, 30.0, 0.5, 20.0],
		// which means stdDev / mean > 0.6. It should be thrown away and interpolated.
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		baseDate := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
		noisyValues := []float64{15.0, 1.0, 30.0, 0.5, 20.0}

		for d := 0; d < 5; d++ {
			day := baseDate.AddDate(0, 0, d)
			for h := 10; h <= 15; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart: ts,
					GTI:         1000.0,
				})

				var actualSolar float64
				switch h {
				case 10:
					actualSolar = 10.0
				case 11:
					actualSolar = 12.0
				case 12:
					actualSolar = noisyValues[d]
				case 13:
					actualSolar = 14.0
				case 14:
					actualSolar = 13.0
				case 15:
					actualSolar = 11.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      actualSolar,
					GridExportKWH: 1.0,
				})
			}
		}

		weather := []types.Weather{
			{
				ForecastHours: weatherHours,
			},
		}

		res, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		// Hour 12 is invalid due to high noise.
		// The valid hours are 10, 11, 13, 14, 15 (5 valid hours >= 4).
		// So Hour 12 should be interpolated between 11 (12.0) and 13 (14.0) -> ~13.0.
		val12 := res[baseDate.Add(12*time.Hour).Unix()]
		assert.InDelta(t, 13.0, val12.SolarKWH, 0.5)
	})

	t.Run("unphysically high hour thrown away and interpolated", func(t *testing.T) {
		// We have 5 days of history for hours 10, 11, 12, 13, 14, 15.
		// Hour 12 has unphysically high data: 30.0 kWh (more than double normal).
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}

		baseDate := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)

		for d := 0; d < 5; d++ {
			day := baseDate.AddDate(0, 0, d)
			for h := 10; h <= 15; h++ {
				ts := day.Add(time.Duration(h) * time.Hour)
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart: ts,
					GTI:         1000.0,
				})

				var actualSolar float64
				switch h {
				case 10:
					actualSolar = 10.0
				case 11:
					actualSolar = 12.0
				case 12:
					actualSolar = 30.0 // unphysically high outlier
				case 13:
					actualSolar = 14.0
				case 14:
					actualSolar = 4.0 // shaded hour to naturally disable regularizer (setting w=1.0)
				case 15:
					actualSolar = 11.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      actualSolar,
					GridExportKWH: 1.0,
				})
			}
		}

		weather := []types.Weather{
			{
				ForecastHours: weatherHours,
			},
		}

		res, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		// Hour 12 is invalid due to being unphysically high.
		// The valid hours are 10, 11, 13, 14, 15 (5 valid hours >= 4).
		// So Hour 12 should be interpolated between 11 (12.0) and 13 (14.0) -> ~13.0.
		val12 := res[baseDate.Add(12*time.Hour).Unix()]
		assert.InDelta(t, 13.0, val12.SolarKWH, 0.5)
	})
}

func TestCalculateSnowFactor(t *testing.T) {
	t.Run("no snow", func(t *testing.T) {
		assert.Equal(t, 1.0, calculateSnowFactor(0.0))
	})

	t.Run("negative snow depth treated as no snow", func(t *testing.T) {
		assert.Equal(t, 1.0, calculateSnowFactor(-1.0))
	})

	t.Run("light dusting just above zero", func(t *testing.T) {
		assert.Equal(t, 0.70, calculateSnowFactor(0.05))
	})

	t.Run("light dusting at boundary 0.2", func(t *testing.T) {
		// 0.2 is NOT > 0.2, so it falls into the > 0.0 case
		assert.Equal(t, 0.70, calculateSnowFactor(0.2))
	})

	t.Run("moderate snow just above 0.2", func(t *testing.T) {
		assert.Equal(t, 0.1, calculateSnowFactor(0.3))
	})

	t.Run("moderate snow at 1cm", func(t *testing.T) {
		assert.Equal(t, 0.1, calculateSnowFactor(1.0))
	})

	t.Run("moderate snow at boundary 5.0", func(t *testing.T) {
		// 5.0 is NOT > 5.0, so it falls into the > 0.2 case
		assert.Equal(t, 0.1, calculateSnowFactor(5.0))
	})

	t.Run("heavy snow just above 5.0", func(t *testing.T) {
		assert.Equal(t, 0.0, calculateSnowFactor(5.1))
	})

	t.Run("very heavy snow", func(t *testing.T) {
		assert.Equal(t, 0.0, calculateSnowFactor(30.0))
	})
}

func TestIsSolarCurtailed(t *testing.T) {
	t.Run("curtailed: no export and battery full", func(t *testing.T) {
		stats := types.EnergyStats{GridExportKWH: 0.0, MaxBatterySOC: 100.0}
		assert.True(t, isSolarCurtailed(stats))
	})

	t.Run("curtailed: minimal export and battery at 98", func(t *testing.T) {
		stats := types.EnergyStats{GridExportKWH: 0.1, MaxBatterySOC: 98.0}
		assert.True(t, isSolarCurtailed(stats))
	})

	t.Run("not curtailed: export above threshold", func(t *testing.T) {
		stats := types.EnergyStats{GridExportKWH: 0.2, MaxBatterySOC: 100.0}
		assert.False(t, isSolarCurtailed(stats))
	})

	t.Run("not curtailed: battery below 98", func(t *testing.T) {
		stats := types.EnergyStats{GridExportKWH: 0.0, MaxBatterySOC: 97.9}
		assert.False(t, isSolarCurtailed(stats))
	})

	t.Run("not curtailed: both conditions fail", func(t *testing.T) {
		stats := types.EnergyStats{GridExportKWH: 5.0, MaxBatterySOC: 50.0}
		assert.False(t, isSolarCurtailed(stats))
	})

	t.Run("not curtailed: zero solar no battery", func(t *testing.T) {
		stats := types.EnergyStats{GridExportKWH: 0.0, MaxBatterySOC: 0.0}
		assert.False(t, isSolarCurtailed(stats))
	})
}

func TestTemperatureEffects(t *testing.T) {
	ctx := context.Background()
	loc := types.SiteLocation{}

	t.Run("hot temperature reduces output", func(t *testing.T) {
		// Create calibration history at 25°C
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}

		// Forecast at two temps: 25°C (STC) and 45°C (hot)
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 45},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		val12 := results[time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC).Unix()]
		val13 := results[time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC).Unix()]

		// Hot temperature should reduce output
		assert.Greater(t, val12.SolarKWH, val13.SolarKWH, "hot temp should produce less")
		assert.Greater(t, val12.TempFactor, val13.TempFactor, "hot temp should have lower tempFactor")
	})

	t.Run("cold temperature increases output", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}

		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
					{TSHourStart: time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 0},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		val12 := results[time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC).Unix()]
		val13 := results[time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC).Unix()]

		// Cold temperature should increase output (higher tempFactor)
		assert.Less(t, val12.SolarKWH, val13.SolarKWH, "cold temp should produce more")
		assert.Less(t, val12.TempFactor, val13.TempFactor, "cold temp should have higher tempFactor")
	})

	t.Run("temp factor at STC is 1.0", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}

		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					// At 25°C ambient with 0 irradiance, Tcell = 25, so TempFactor = 1.0
					// But we need irradiance > 0 for projection. With GTI=800 and Tamb=25:
					// Tcell = 25 + (800/800)*(45-20) = 25 + 25 = 50°C
					// TempFactor = 1.0 - (50-25)*0.0035 = 0.9125
					// To get TempFactor=1.0, we need Tcell=25, i.e. Tamb + irr/800*25 = 25
					// With GTI=800: Tamb = 25 - 25 = 0°C
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 0},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		val12 := results[time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC).Unix()]

		// At Tamb=0°C and GTI=800: Tcell = 0 + (800/800)*(45-20) = 25°C → TempFactor = 1.0
		assert.InDelta(t, 1.0, val12.TempFactor, 0.001)
	})

	t.Run("cell temperature clamped at extremes", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}

		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 25},
					// Extremely cold: Tamb=-100, Tcell = -100 + 25 = -75, clamped to -40
					{TSHourStart: time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: -100},
					// Extremely hot: Tamb=100, Tcell = 100 + 25 = 125, clamped to 80
					{TSHourStart: time.Date(2024, 1, 1, 14, 0, 0, 0, time.UTC), GTI: 800, TemperatureC: 100},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		val13 := results[time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC).Unix()]
		val14 := results[time.Date(2024, 1, 1, 14, 0, 0, 0, time.UTC).Unix()]

		// Clamped to -40: TempFactor = 1.0 - (-40 - 25) * 0.0035 = 1.2275
		assert.InDelta(t, 1.2275, val13.TempFactor, 0.001)

		// Clamped to 80: TempFactor = 1.0 - (80 - 25) * 0.0035 = 0.8075
		assert.InDelta(t, 0.8075, val14.TempFactor, 0.001)
	})

	t.Run("uncertainty from model GHI spread and DHI keeps SolarKWH unbiased", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC), SolarKWH: 10.0, GridExportKWH: 5.0},
		}
		h12 := time.Date(2024, 1, 1, 12, 0, 0, 0, time.UTC)
		h13 := time.Date(2024, 1, 1, 13, 0, 0, 0, time.UTC)
		h14 := time.Date(2024, 1, 1, 14, 0, 0, 0, time.UTC)
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					// Clear, low DHI (30 W/m²), tight model agreement (spread = 10 W/m²) -> ~0 uncertainty
					{TSHourStart: h12, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 800, GTI: 800, DHI: 30, TemperatureC: 25, CloudCoverPercent: 5.0}},
					// Broken clouds, moderate DHI (175 W/m²), moderate model spread (137.5 W/m²) -> moderate uncertainty
					{TSHourStart: h13, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 500, GTI: 500, DHI: 175, TemperatureC: 25, CloudCoverPercent: 50.0}},
					// High scatter DHI (300 W/m²), severe model disagreement (spread = 300 W/m²) -> max uncertainty (35%)
					{TSHourStart: h14, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 400, GTI: 400, DHI: 300, TemperatureC: 25, CloudCoverPercent: 80.0}},
				},
				ModelForecasts: map[string][]types.HourlyWeatherMetrics{
					"ncep_nbm_conus": {
						{GHI: 805},
						{GHI: 570},
						{GHI: 550},
					},
					"ecmwf_ifs025": {
						{GHI: 795},
						{GHI: 432.5},
						{GHI: 250},
					},
				},
			},
		}

		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		r12 := results[h12.Unix()]
		r13 := results[h13.Unix()]
		r14 := results[h14.Unix()]

		assert.InDelta(t, 0.0, r12.UncertaintyKWH, 1e-6, "clear low-spread hour should have zero uncertainty")
		assert.InDelta(t, 10.0, r12.ModelGHISpread, 1e-6)
		assert.Greater(t, r13.UncertaintyKWH, 0.0, "moderate DHI/spread should yield positive uncertainty")
		assert.InDelta(t, r14.SolarKWH*maxSolarUncertaintyFraction, r14.UncertaintyKWH, 1e-4, "max DHI + max model spread should hit maxSolarUncertaintyFraction")
		assert.InDelta(t, 300.0, r14.ModelGHISpread, 1e-6)
		assert.Greater(t, r14.UncertaintyKWH/r14.SolarKWH, r13.UncertaintyKWH/r13.SolarKWH, "uncertainty ratio should scale monotonically with spread and DHI")
	})

	t.Run("diffuse fraction similarity isolates pure overcast from partly cloudy", func(t *testing.T) {
		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		var history []types.EnergyStats
		var weather []types.Weather
		// 4 historical days at hour 12 with identical GTI=300 and CloudCover=80%,
		// but half are pure overcast (DHI/GHI=1.0 -> higher actual efficiency) and
		// half are partly cloudy (DHI/GHI=0.25 -> lower actual efficiency).
		for d := 0; d < 6; d++ {
			day := base.AddDate(0, 0, d)
			h12 := day.Add(12 * time.Hour)
			var dhi, solar float64
			if d%2 == 0 {
				dhi = 300 // diffuseFrac = 1.0 (pure overcast)
				solar = 4.5
			} else {
				dhi = 75 // diffuseFrac = 0.25 (mostly direct)
				solar = 2.5
			}
			history = append(history, types.EnergyStats{TSHourStart: h12, SolarKWH: solar, GridExportKWH: solar})
			weather = append(weather, types.Weather{
				TSDayStart: day,
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: h12, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 300, GTI: 300, DHI: dhi, TemperatureC: 25, CloudCoverPercent: 80}},
				},
			})
		}
		// Target forecast day 1: pure overcast (DHI/GHI = 1.0), Target forecast day 2: direct-heavy (DHI/GHI = 0.25)
		targetOvercast := base.AddDate(0, 0, 6).Add(12 * time.Hour)
		targetDirect := base.AddDate(0, 0, 7).Add(12 * time.Hour)
		weather = append(weather,
			types.Weather{
				TSDayStart: base.AddDate(0, 0, 6),
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: targetOvercast, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 300, GTI: 300, DHI: 300, TemperatureC: 25, CloudCoverPercent: 80}},
				},
			},
			types.Weather{
				TSDayStart: base.AddDate(0, 0, 7),
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: targetDirect, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 300, GTI: 300, DHI: 75, TemperatureC: 25, CloudCoverPercent: 80}},
				},
			},
		)

		results, _ := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 6), history, weather, loc)
		overcastPred := results[targetOvercast.Unix()].SolarKWH
		directPred := results[targetDirect.Unix()].SolarKWH
		assert.Greater(t, overcastPred, directPred+1.0, "diffuse fraction similarity should separate pure overcast from direct-heavy hours at identical GTI and CloudCover")
	})

	t.Run("cloud layer similarity separates low stratus from mid/high clouds", func(t *testing.T) {
		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		var history []types.EnergyStats
		var weather []types.Weather
		// 6 historical days at hour 12 with identical GTI=400, DHI=200, and total CloudCover=80%,
		// but alternating between low-stratus (CloudLow=80 -> 5.0 kWh) and high-cloud (CloudHigh=80 -> 3.0 kWh).
		for d := 0; d < 6; d++ {
			day := base.AddDate(0, 0, d)
			h12 := day.Add(12 * time.Hour)
			hw := types.HourlyWeather{
				TSHourStart: h12,
				HourlyWeatherMetrics: types.HourlyWeatherMetrics{
					GHI: 400, GTI: 400, DHI: 200, TemperatureC: 25, CloudCoverPercent: 80,
				},
			}
			var solar float64
			if d%2 == 0 {
				hw.CloudCoverLowPercent = 80
				solar = 5.0
			} else {
				hw.CloudCoverHighPercent = 80
				solar = 3.0
			}
			history = append(history, types.EnergyStats{TSHourStart: h12, SolarKWH: solar, GridExportKWH: solar})
			weather = append(weather, types.Weather{TSDayStart: day, ForecastHours: []types.HourlyWeather{hw}})
		}
		targetLow := base.AddDate(0, 0, 6).Add(12 * time.Hour)
		targetHigh := base.AddDate(0, 0, 7).Add(12 * time.Hour)
		weather = append(weather,
			types.Weather{
				TSDayStart: base.AddDate(0, 0, 6),
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: targetLow, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 400, GTI: 400, DHI: 200, TemperatureC: 25, CloudCoverPercent: 80, CloudCoverLowPercent: 80}},
				},
			},
			types.Weather{
				TSDayStart: base.AddDate(0, 0, 7),
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: targetHigh, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 400, GTI: 400, DHI: 200, TemperatureC: 25, CloudCoverPercent: 80, CloudCoverHighPercent: 80}},
				},
			},
		)

		results, _ := CalculateWeatherSolar(ctx, base.AddDate(0, 0, 6), history, weather, loc)
		lowPred := results[targetLow.Unix()].SolarKWH
		highPred := results[targetHigh.Unix()].SolarKWH
		assert.Greater(t, lowPred, highPred+0.8, "cloud-layer similarity should separate low stratus from high clouds at identical total CloudCover")
	})

	t.Run("null or zero model hour during daylight does not inflate modelGHISpread", func(t *testing.T) {
		h12 := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
		history := []types.EnergyStats{
			{TSHourStart: h12, SolarKWH: 6.0, GridExportKWH: 6.0},
		}
		weather := []types.Weather{
			{
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: h12, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 700, GTI: 700, DHI: 40, TemperatureC: 25, CloudCoverPercent: 5}},
				},
				ModelForecasts: map[string][]types.HourlyWeatherMetrics{
					"ecmwf_ifs025":   {{GHI: 700, DHI: 40, DNI: 660}},
					"icon_seamless":  {{GHI: 690, DHI: 40, DNI: 650}},
					"ncep_nbm_conus": {{GHI: 0, DHI: 0, DNI: 0}}, // missing/null model hour
				},
			},
		}
		results, _ := CalculateWeatherSolar(ctx, time.Time{}, history, weather, loc)
		r12 := results[h12.Unix()]
		assert.InDelta(t, 10.0, r12.ModelGHISpread, 1e-6, "missing all-zero model hour must be skipped when computing daylight GHI spread")
		assert.InDelta(t, 0.0, r12.UncertaintyKWH, 1e-6, "clear tight-agreement hour must remain zero uncertainty despite missing 3rd model")
	})

	t.Run("uncertainty fallback without ModelForecasts and clipping cap reduction", func(t *testing.T) {
		// Fallback path without ModelForecasts (uses DHI + CloudCoverPercent)
		uncNoModels := calculateSolarUncertaintyKWH(6.0, 300.0, -1.0, 85.0)
		assert.InDelta(t, 6.0*maxSolarUncertaintyFraction, uncNoModels, 1e-4)
		assert.InDelta(t, 0.0, calculateSolarUncertaintyKWH(6.0, 40.0, -1.0, 10.0), 1e-6)

		// Clipping cap reduction: when unclipped = 10 kWh and clippingCap = 5 kWh,
		// even a 35% drop (6.5 kWh) still exceeds 5 kWh, so AC downside uncertainty is 0.
		base := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		var history []types.EnergyStats
		var weather []types.Weather
		// 5 prior days: hour 11 is unclipped (GTI=400 -> 4.0 kWh, eff ≈ 0.011), hour 12 is clipped at 5.0 kWh (GTI=900)
		for d := 0; d < 5; d++ {
			day := base.AddDate(0, 0, d)
			h11 := day.Add(11 * time.Hour)
			h12 := day.Add(12 * time.Hour)
			history = append(history,
				types.EnergyStats{TSHourStart: h11, SolarKWH: 4.0, GridExportKWH: 4.0},
				types.EnergyStats{TSHourStart: h12, SolarKWH: 5.0, GridExportKWH: 5.0},
			)
			weather = append(weather, types.Weather{
				TSDayStart: day,
				ForecastHours: []types.HourlyWeather{
					{TSHourStart: h11, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 400, GTI: 400, DHI: 100, TemperatureC: 25, CloudCoverPercent: 20}},
					{TSHourStart: h12, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 900, GTI: 900, DHI: 100, TemperatureC: 25, CloudCoverPercent: 20}},
				},
			})
		}
		targetDay := base.AddDate(0, 0, 5)
		targetH12 := targetDay.Add(12 * time.Hour)
		weather = append(weather, types.Weather{
			TSDayStart: targetDay,
			ForecastHours: []types.HourlyWeather{
				{TSHourStart: targetH12, HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 950, GTI: 950, DHI: 300, TemperatureC: 25, CloudCoverPercent: 80}},
			},
		})
		results, params := CalculateWeatherSolar(ctx, targetDay, history, weather, loc)
		require.InDelta(t, 5.0, params.ClippingCapKWH, 0.1)
		r12 := results[targetH12.Unix()]
		assert.InDelta(t, 5.0, r12.SolarKWH, 0.1)
		assert.Less(t, r12.UncertaintyKWH, 0.1, "heavily clipped oversized array should have near-zero AC downside uncertainty")
	})

	t.Run("mid or high cloud overcast does not match clear sky as similarCloud", func(t *testing.T) {
		targetMid := forecastSimilarityTarget{gti: 500, cloudCover: 100, cloudMid: 100, hasCloudLayers: true, diffuseFrac: -1}
		clearHist := []historicalHourCache{
			{hourOfDay: 12, gti: 500, cloudCover: 0, diffuseFrac: -1, solarKWH: 5.0, denom: 500, eff: 0.01, minEffRatio: 0.5, recencyWeight: 1.0, isValid: true},
			{hourOfDay: 12, gti: 500, cloudCover: 0, diffuseFrac: -1, solarKWH: 5.0, denom: 500, eff: 0.01, minEffRatio: 0.5, recencyWeight: 1.0, isValid: true},
			{hourOfDay: 12, gti: 500, cloudCover: 0, diffuseFrac: -1, solarKWH: 5.0, denom: 500, eff: 0.01, minEffRatio: 0.5, recencyWeight: 1.0, isValid: true},
		}
		_, similarCount := computeSimilarityEfficiency(targetMid, clearHist, 0.01)
		assert.Equal(t, 0, similarCount, "0% clear sky must not count as similarCloud for 100% mid-cloud overcast")

		// Diffuse fraction edge cases
		assert.Equal(t, -1.0, computeDiffuseFraction(types.HourlyWeather{HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 10, DHI: 10}}))
		assert.Equal(t, 1.0, computeDiffuseFraction(types.HourlyWeather{HourlyWeatherMetrics: types.HourlyWeatherMetrics{GHI: 100, DHI: 130}}))
	})
}

func TestCalculateGTI(t *testing.T) {
	t.Run("below horizon returns zero", func(t *testing.T) {
		gti := calculateGTI(800.0, 100.0, 0.0, 180.0, 30.0, 180.0)
		assert.Equal(t, 0.0, gti)
	})

	t.Run("negative elevation returns zero", func(t *testing.T) {
		gti := calculateGTI(800.0, 100.0, -5.0, 180.0, 30.0, 180.0)
		assert.Equal(t, 0.0, gti)
	})

	t.Run("tilted south-facing array at solar noon", func(t *testing.T) {
		// Sun at 60° elevation, due south (180°), array tilted 30° facing south (180°)
		// AOI: cos(AOI) = sin(60°)*cos(30°) + cos(60°)*sin(30°)*cos(0°)
		//              = 0.866*0.866 + 0.5*0.5*1.0
		//              = 0.75 + 0.25 = 1.0 → AOI = 0° (perfect alignment)
		// Direct = 800 * 1.0 = 800
		// Diffuse = 100 * (1 + cos(30°)) / 2 = 100 * (1 + 0.866) / 2 = 93.3
		gti := calculateGTI(800.0, 100.0, 60.0, 180.0, 30.0, 180.0)
		assert.InDelta(t, 893.3, gti, 1.0)
	})

	t.Run("sun behind array", func(t *testing.T) {
		// Sun in the north (0°), array facing south (180°) at 45° tilt, sun at 30° elevation
		// The sun is behind the array, so direct component should be 0 (cos(AOI) < 0 → clamped to 0)
		// Only diffuse remains: 100 * (1 + cos(45°)) / 2 = 100 * (1 + 0.707) / 2 = 85.35
		gti := calculateGTI(800.0, 100.0, 30.0, 0.0, 45.0, 180.0)
		assert.InDelta(t, 85.35, gti, 1.0)
	})

	t.Run("horizontal array gets full beam", func(t *testing.T) {
		// Already tested in TestSolarCalculations, but verify at lower elevation
		// Sun at 45° elevation, tilt=0°, AOI = 90° - 45° = 45°
		// Direct = 800 * cos(45°) = 800 * 0.707 = 565.7
		// Diffuse = 100 * (1 + cos(0°)) / 2 = 100
		gti := calculateGTI(800.0, 100.0, 45.0, 180.0, 0.0, 180.0)
		assert.InDelta(t, 665.7, gti, 1.0)
	})

	t.Run("zero DNI only diffuse", func(t *testing.T) {
		// Overcast day: no direct beam, only diffuse
		// Diffuse on horizontal: 200 * (1 + cos(0°)) / 2 = 200
		gti := calculateGTI(0.0, 200.0, 45.0, 180.0, 0.0, 180.0)
		assert.InDelta(t, 200.0, gti, 0.1)
	})

	t.Run("trigonometric and vector GTI parity across tilts, azimuths, and East-West splits", func(t *testing.T) {
		refGTI := func(dni, dhi, elevation, sunAzimuth, arrayTilt, arrayAzimuth float64) float64 {
			if elevation <= 0 {
				return 0.0
			}
			if arrayAzimuth < 0 {
				eastFrac := -arrayAzimuth
				westFrac := 1.0 - eastFrac
				gtiE := dhi*(1.0+math.Cos(arrayTilt*math.Pi/180.0))/2.0 + dni*math.Max(0.0, math.Cos(calculateAngleOfIncidence(elevation, sunAzimuth, arrayTilt, 90.0)))
				gtiW := dhi*(1.0+math.Cos(arrayTilt*math.Pi/180.0))/2.0 + dni*math.Max(0.0, math.Cos(calculateAngleOfIncidence(elevation, sunAzimuth, arrayTilt, 270.0)))
				return eastFrac*gtiE + westFrac*gtiW
			}
			diffuse := dhi * (1.0 + math.Cos(arrayTilt*math.Pi/180.0)) / 2.0
			cosAOI := math.Cos(calculateAngleOfIncidence(elevation, sunAzimuth, arrayTilt, arrayAzimuth))
			if cosAOI < 0 {
				cosAOI = 0.0
			}
			return dni*cosAOI + diffuse
		}

		for _, el := range []float64{-10.0, 0.0, 5.0, 32.5, 68.0, 89.5} {
			for _, sunAz := range []float64{65.0, 90.0, 135.0, 180.0, 245.0, 295.0} {
				for _, tilt := range []float64{0.0, 25.0, 42.0} {
					for _, arrAz := range []float64{0.0, 45.0, 90.0, 135.0, 180.0, 225.0, 270.0, 315.0, -0.3, -0.5, -0.7} {
						expected := refGTI(750.0, 120.0, el, sunAz, tilt, arrAz)
						actual := CalculateGTI(750.0, 120.0, el, sunAz, tilt, arrAz)
						assert.InDelta(t, expected, actual, 1e-9)
					}
				}
			}
		}

		dayStart := time.Date(2024, 6, 21, 0, 0, 0, 0, time.UTC)
		for h := 0; h < 24; h++ {
			hourStart := dayStart.Add(time.Duration(h) * time.Hour)
			vecs, hasSun := calculateHourlySlotVectors(hourStart, 41.8781, -87.6298)
			var slotEl, slotAz [4]float64
			anyPosAbove := false
			for i := 0; i < 4; i++ {
				offset := time.Duration(450+i*900) * time.Second
				slotEl[i], slotAz[i] = calculateSunPosition(hourStart.Add(offset), 41.8781, -87.6298)
				if slotEl[i] > 0 {
					anyPosAbove = true
				}
			}
			assert.Equal(t, anyPosAbove, hasSun)

			for _, tilt := range []float64{0.0, 25.0, 40.0} {
				for _, arrAz := range []float64{0.0, 90.0, 135.0, 180.0, 225.0, 270.0, -0.3, -0.5, -0.7} {
					var expectedSum float64
					for i := 0; i < 4; i++ {
						expectedSum += refGTI(800.0, 110.0, slotEl[i], slotAz[i], tilt, arrAz)
					}
					expectedHourly := expectedSum / 4.0
					actualHourly := calculateHourlyGTIFromVec(800.0, 110.0, vecs, tilt, arrAz)
					assert.InDelta(t, expectedHourly, actualHourly, 1e-9)
				}
			}
		}
	})
}

func TestCalculateSunPosition(t *testing.T) {
	t.Run("summer solstice solar noon Chicago", func(t *testing.T) {
		// Chicago: 41.8781°N, -87.6298°W
		// Solar noon on June 21 is approximately 12:53 CDT (17:53 UTC)
		// At solar noon, azimuth should be ~180° (due south)
		// Max elevation at summer solstice for 41.88°N ≈ 90 - 41.88 + 23.44 = 71.56°
		tm := time.Date(2024, 6, 21, 17, 53, 0, 0, time.UTC)
		el, az := calculateSunPosition(tm, 41.8781, -87.6298)

		assert.InDelta(t, 71.5, el, 1.5, "summer solstice max elevation for Chicago")
		assert.InDelta(t, 180.0, az, 5.0, "solar noon azimuth should be ~due south")
	})

	t.Run("winter solstice solar noon Chicago", func(t *testing.T) {
		// Max elevation at winter solstice for 41.88°N ≈ 90 - 41.88 - 23.44 = 24.68°
		tm := time.Date(2024, 12, 21, 17, 53, 0, 0, time.UTC)
		el, az := calculateSunPosition(tm, 41.8781, -87.6298)

		assert.InDelta(t, 24.7, el, 1.5, "winter solstice max elevation for Chicago")
		assert.InDelta(t, 180.0, az, 5.0, "solar noon azimuth should be ~due south")
	})

	t.Run("night time sun below horizon", func(t *testing.T) {
		// Midnight in Chicago (06:00 UTC in summer)
		tm := time.Date(2024, 6, 21, 6, 0, 0, 0, time.UTC)
		el, _ := calculateSunPosition(tm, 41.8781, -87.6298)

		assert.Less(t, el, 0.0, "sun should be below horizon at midnight")
	})

	t.Run("equator equinox", func(t *testing.T) {
		// At the equator on the equinox, the sun at solar noon should be ~90° elevation
		// March 20 2024 at ~12:00 UTC (solar noon at 0° longitude)
		tm := time.Date(2024, 3, 20, 12, 0, 0, 0, time.UTC)
		el, _ := calculateSunPosition(tm, 0.0, 0.0)

		assert.InDelta(t, 90.0, el, 2.0, "equator equinox noon should be near zenith")
	})
}

func TestCalculateSolarClippingCap(t *testing.T) {
	ctx := context.Background()
	baseTime := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)

	t.Run("basic threshold logic under 2.0", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: baseTime, SolarKWH: 1.5},
			{TSHourStart: baseTime.Add(time.Hour), SolarKWH: 1.8},
		}
		capVal := calculateSolarClippingCap(ctx, history, time.UTC)
		assert.Equal(t, 0.0, capVal)
	})

	t.Run("no false clipping (bell curve peak)", func(t *testing.T) {
		history := []types.EnergyStats{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			peaks := []float64{5.0, 5.8, 5.2, 5.5, 6.0}
			for h := 8; h <= 16; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				var val float64
				switch h {
				case 12:
					val = peaks[d]
				case 11, 13:
					val = peaks[d] * 0.7
				default:
					val = peaks[d] * 0.3
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      val,
					GridExportKWH: 1.0,
				})
			}
		}
		capVal := calculateSolarClippingCap(ctx, history, time.UTC)
		assert.Equal(t, 0.0, capVal)
	})

	t.Run("clipping cap learned from day plateaus", func(t *testing.T) {
		history := []types.EnergyStats{}
		// 5 days of history
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 8; h <= 16; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				val := 2.0
				switch h {
				case 11, 12, 13:
					val = 5.0 // plateau at 5.0
				case 10, 14:
					val = 4.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart: ts,
					SolarKWH:    val,
				})
			}
		}
		capVal := calculateSolarClippingCap(ctx, history, time.UTC)
		assert.InDelta(t, 5.0, capVal, 0.01)
	})

	t.Run("clipping cap learned from 2-hour day plateau", func(t *testing.T) {
		history := []types.EnergyStats{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 8; h <= 16; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				val := 1.0
				switch h {
				case 12, 13:
					val = 6.0 // 2-hour plateau at 6.0
				case 11, 14:
					val = 4.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart: ts,
					SolarKWH:    val,
				})
			}
		}
		capVal := calculateSolarClippingCap(ctx, history, time.UTC)
		assert.InDelta(t, 6.0, capVal, 0.01)
	})

	t.Run("fallback to frequency count with 3 occurrences", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: baseTime.AddDate(0, 0, 1), SolarKWH: 8.0},
			{TSHourStart: baseTime.AddDate(0, 0, 2), SolarKWH: 8.0},
			{TSHourStart: baseTime.AddDate(0, 0, 3), SolarKWH: 8.0},
		}
		capVal := calculateSolarClippingCap(ctx, history, time.UTC)
		assert.InDelta(t, 8.0, capVal, 0.01)
	})

	t.Run("fallback to frequency count with 2 occurrences rejected", func(t *testing.T) {
		history := []types.EnergyStats{
			{TSHourStart: baseTime.AddDate(0, 0, 1), SolarKWH: 8.0},
			{TSHourStart: baseTime.AddDate(0, 0, 2), SolarKWH: 8.0},
		}
		capVal := calculateSolarClippingCap(ctx, history, time.UTC)
		assert.Equal(t, 0.0, capVal)
	})

	t.Run("rejecting false clipping when max is significantly higher", func(t *testing.T) {
		history := []types.EnergyStats{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 10; h <= 14; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				var val float64
				if d == 0 {
					if h == 12 {
						val = 10.0 // higher peak
					} else {
						val = 5.0
					}
				} else {
					if h == 11 || h == 12 || h == 13 {
						val = 6.0 // plateau at 6.0
					} else {
						val = 3.0
					}
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      val,
					GridExportKWH: 1.0,
				})
			}
		}
		capVal := calculateSolarClippingCap(ctx, history, time.UTC)
		// The 6.0 plateau should be rejected because maxSolarKWH is 10.0 (10.0 > 6.0*1.05 and 10.0 > 6.0+0.3)
		assert.Equal(t, 0.0, capVal)
	})

	t.Run("clipping cap learned when UTC timestamps cross 00:00Z in local timezone", func(t *testing.T) {
		honoluluLoc, err := time.LoadLocation("Pacific/Honolulu")
		require.NoError(t, err)

		// Local 12:00..16:00 HST (UTC-10) corresponds to 22:00Z, 23:00Z on June 1
		// and 00:00Z, 01:00Z, 02:00Z on June 2.
		// Formatting in UTC splits the plateau across two days and yields 0.0,
		// whereas formatting in timeLoc groups the full local day plateau at 5.0 kWh.
		history := []types.EnergyStats{
			{TSHourStart: time.Date(2024, 6, 1, 22, 0, 0, 0, time.UTC), SolarKWH: 3.5},
			{TSHourStart: time.Date(2024, 6, 1, 23, 0, 0, 0, time.UTC), SolarKWH: 5.0},
			{TSHourStart: time.Date(2024, 6, 2, 0, 0, 0, 0, time.UTC), SolarKWH: 5.0},
			{TSHourStart: time.Date(2024, 6, 2, 1, 0, 0, 0, time.UTC), SolarKWH: 4.9},
			{TSHourStart: time.Date(2024, 6, 2, 2, 0, 0, 0, time.UTC), SolarKWH: 3.5},
		}

		assert.Equal(t, 0.0, calculateSolarClippingCap(ctx, history, time.UTC))
		assert.InDelta(t, 5.0, calculateSolarClippingCap(ctx, history, honoluluLoc), 0.01)
	})

	t.Run("out-of-order clipping days and zero or night hours", func(t *testing.T) {
		day1 := time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)
		day2 := time.Date(2024, 6, 2, 0, 0, 0, 0, time.UTC)
		day3 := time.Date(2024, 6, 3, 0, 0, 0, 0, time.UTC)

		// Interleave readings across days out of chronological order alongside zero timestamps and night hours.
		shuffled := []types.EnergyStats{
			{TSHourStart: time.Time{}, SolarKWH: 0.0},
			{TSHourStart: day3.Add(13 * time.Hour), SolarKWH: 5.4},
			{TSHourStart: day1.Add(2 * time.Hour), SolarKWH: 0.0},
			{TSHourStart: day1.Add(11 * time.Hour), SolarKWH: 5.2},
			{TSHourStart: day2.Add(12 * time.Hour), SolarKWH: 4.1},
			{TSHourStart: day3.Add(11 * time.Hour), SolarKWH: 5.35},
			{TSHourStart: day1.Add(13 * time.Hour), SolarKWH: 5.15},
			{TSHourStart: day2.Add(6 * time.Hour), SolarKWH: 0.3},
			{TSHourStart: day3.Add(12 * time.Hour), SolarKWH: 5.4},
			{TSHourStart: day1.Add(12 * time.Hour), SolarKWH: 5.2},
			{TSHourStart: day2.Add(13 * time.Hour), SolarKWH: 3.2},
		}

		sorted := append([]types.EnergyStats(nil), shuffled...)
		sort.Slice(sorted, func(i, j int) bool {
			return sorted[i].TSHourStart.Before(sorted[j].TSHourStart)
		})

		capShuffled := calculateSolarClippingCap(ctx, shuffled, time.UTC)
		capSorted := calculateSolarClippingCap(ctx, sorted, time.UTC)
		assert.Equal(t, capSorted, capShuffled)
		assert.InDelta(t, 5.4, capShuffled, 0.01)
	})

	t.Run("frequency fallback tie prefers higher bucket regardless of order", func(t *testing.T) {
		// Single reading per day avoids daily plateau detection (count < 3 per day),
		// while 7.6 and 7.9 each occur 3 times above 0.9 * 8.0 = 7.2.
		asc := []types.EnergyStats{
			{TSHourStart: baseTime.AddDate(0, 0, 1), SolarKWH: 7.6},
			{TSHourStart: baseTime.AddDate(0, 0, 2), SolarKWH: 7.6},
			{TSHourStart: baseTime.AddDate(0, 0, 3), SolarKWH: 7.6},
			{TSHourStart: baseTime.AddDate(0, 0, 4), SolarKWH: 7.9},
			{TSHourStart: baseTime.AddDate(0, 0, 5), SolarKWH: 7.9},
			{TSHourStart: baseTime.AddDate(0, 0, 6), SolarKWH: 7.9},
			{TSHourStart: baseTime.AddDate(0, 0, 7), SolarKWH: 8.0},
		}
		desc := []types.EnergyStats{
			{TSHourStart: baseTime.AddDate(0, 0, 7), SolarKWH: 8.0},
			{TSHourStart: baseTime.AddDate(0, 0, 6), SolarKWH: 7.9},
			{TSHourStart: baseTime.AddDate(0, 0, 5), SolarKWH: 7.9},
			{TSHourStart: baseTime.AddDate(0, 0, 4), SolarKWH: 7.9},
			{TSHourStart: baseTime.AddDate(0, 0, 3), SolarKWH: 7.6},
			{TSHourStart: baseTime.AddDate(0, 0, 2), SolarKWH: 7.6},
			{TSHourStart: baseTime.AddDate(0, 0, 1), SolarKWH: 7.6},
		}

		assert.InDelta(t, 7.9, calculateSolarClippingCap(ctx, asc, time.UTC), 0.001)
		assert.InDelta(t, 7.9, calculateSolarClippingCap(ctx, desc, time.UTC), 0.001)
	})

	t.Run("frequency fallback map path when peak buckets span 128 or more values", func(t *testing.T) {
		// maxSolarKWH = 150.0 -> 0.9 * 150.0 = 135.0 -> buckets [1350..1500] span 151 >= 128 values.
		history := []types.EnergyStats{
			{TSHourStart: baseTime.AddDate(0, 0, 1), SolarKWH: 146.0},
			{TSHourStart: baseTime.AddDate(0, 0, 2), SolarKWH: 146.0},
			{TSHourStart: baseTime.AddDate(0, 0, 3), SolarKWH: 146.0},
			{TSHourStart: baseTime.AddDate(0, 0, 4), SolarKWH: 149.2},
			{TSHourStart: baseTime.AddDate(0, 0, 5), SolarKWH: 149.2},
			{TSHourStart: baseTime.AddDate(0, 0, 6), SolarKWH: 149.2},
			{TSHourStart: baseTime.AddDate(0, 0, 7), SolarKWH: 150.0},
		}
		assert.InDelta(t, 149.2, calculateSolarClippingCap(ctx, history, time.UTC), 0.001)
	})

	t.Run("calculateSolarClippingCap avoids per-hour date formatting and map allocations", func(t *testing.T) {
		chiLoc, err := time.LoadLocation("America/Chicago")
		require.NoError(t, err)

		silentLogger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}))
		benchCtx := log.With(context.Background(), silentLogger)

		start := time.Date(2024, 6, 1, 0, 0, 0, 0, chiLoc)
		history := make([]types.EnergyStats, 0, 35*24)
		for d := 0; d < 35; d++ {
			dayStart := start.AddDate(0, 0, d)
			for h := 0; h < 24; h++ {
				var solar float64
				switch h {
				case 11, 12, 13:
					solar = 7.6
				case 9, 10, 14, 15:
					solar = 5.2
				case 7, 8, 16, 17:
					solar = 1.8
				}
				history = append(history, types.EnergyStats{
					TSHourStart: dayStart.Add(time.Duration(h) * time.Hour).UTC(),
					SolarKWH:    solar,
				})
			}
		}

		var capVal float64
		allocs := testing.AllocsPerRun(50, func() {
			capVal = calculateSolarClippingCap(benchCtx, history, chiLoc)
		})
		assert.InDelta(t, 7.6, capVal, 0.01)
		assert.LessOrEqual(t, allocs, 10.0, "expected stack-backed peak tracking without per-hour string/map allocations")
	})
}

func TestCalibrateSolarScaleFactor(t *testing.T) {
	ctx := context.Background()
	getIrr := func(hw types.HourlyWeather) float64 {
		return hw.GTI
	}
	baseTime := time.Date(2024, 6, 1, 12, 0, 0, 0, time.UTC)
	evalTime := baseTime.AddDate(0, 0, 10) // 10 days later, so no currentHour is hit
	timeLoc, err := time.LoadLocation("America/Chicago")
	if err != nil {
		t.Fatalf("failed to load timezone: %v", err)
	}

	runCalib := func(now time.Time, history []types.EnergyStats, weather []types.Weather, clippingCap float64) SolarCalibration {
		weatherByHour := make(map[int64]types.HourlyWeather)
		for _, w := range weather {
			for _, hw := range w.ForecastHours {
				weatherByHour[hw.TSHourStart.Unix()] = hw
			}
		}
		statsByHour := make(map[int64]types.EnergyStats, len(history))
		for _, st := range history {
			statsByHour[st.TSHourStart.Unix()] = st
		}
		return calibrateSolarScaleFactor(now, timeLoc, weatherByHour, statsByHour, clippingCap, getIrr)
	}

	t.Run("ignoring low generation", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 10; h <= 14; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				gti := 1000.0
				if h == 10 {
					gti = 15.0 // low irradiance < 25
				}
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          gti,
					TemperatureC: 25.0,
				})
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      1.0, // scale down to avoid clipping cap detection (<= 2.0)
					GridExportKWH: 1.0,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		clippingCap := calculateSolarClippingCap(ctx, history, timeLoc)
		calib := runCalib(evalTime, history, weather, clippingCap)
		localHour10 := baseTime.Add(-2 * time.Hour).In(timeLoc).Hour() // 10:00 UTC
		// Since hour 10 was ignored, it is circularly interpolated.
		// Its efficiency should be close to ~0.00112, not ~0.07.
		assert.Less(t, calib.HourlyEffs[localHour10], 0.005)
	})

	t.Run("evaluating scale factors across hours", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 11; h <= 13; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				var gti float64
				var solar float64
				if d == 0 {
					gti = 200.0
					solar = 0.2 // scaled down to keep maxSolarKWH <= 2.0
				} else {
					gti = 1000.0
					solar = 1.5 // scaled down
				}
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          gti,
					TemperatureC: 25.0,
				})
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      solar,
					GridExportKWH: 1.0,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		clippingCap := calculateSolarClippingCap(ctx, history, timeLoc)
		calib := runCalib(evalTime, history, weather, clippingCap)

		// Expected staticEff calculated using ratio estimator sum/sum:
		// On Day 1: gti = 200. Tcell = 25 + (200/800)*25 = 31.25. TempFactor = 1 - 6.25*0.0035 = 0.978125.
		// On Day 2-5: gti = 1000. Tcell = 56.25. TempFactor = 0.890625.
		// Total Solar = 0.2 * 3 + 1.5 * 3 * 4 = 18.6.
		// Total Denom = 3 * (200 * 0.978125) + 12 * (1000 * 0.890625) = 11274.375.
		// Expected staticEff = 18.6 / 11274.375 = 0.0016497.
		assert.InDelta(t, 0.0016497, calib.HourlyEffs[0], 0.0001)
	})

	t.Run("rejecting outliers", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 10; h <= 15; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          1000.0,
					TemperatureC: 25.0,
				})
				var val float64
				switch h {
				case 10:
					val = 10.0
				case 11:
					val = 12.0
				case 12:
					val = 30.0 // outlier!
				case 13:
					val = 14.0
				case 14:
					val = 4.0 // shaded hour to ensure w = 1.0
				case 15:
					val = 11.0
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      val,
					GridExportKWH: 1.0,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		clippingCap := calculateSolarClippingCap(ctx, history, timeLoc)
		calib := runCalib(evalTime, history, weather, clippingCap)
		localHour12 := baseTime.In(timeLoc).Hour() // 12:00 UTC
		// Since hour 12 is an outlier, it should be thrown away and interpolated between hour 11 and 13.
		// Expected efficiency at hour 12: interpolated between hour 11 (~0.01347) and hour 13 (~0.01572) -> ~0.0146.
		assert.InDelta(t, 0.0146, calib.HourlyEffs[localHour12], 0.001)
	})

	t.Run("ignoring snowy hours", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 10; h <= 14; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				snow := 0.0
				if h == 12 {
					snow = 1.0 // snowy hour
				}
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          1000.0,
					SnowDepthCM:  snow,
					TemperatureC: 25.0,
				})
				val := 1.0 // scaled down
				if h == 12 {
					val = 0.1 // snowy hours have degraded solar (ignored because <= 0.5 or because of snow depth)
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      val,
					GridExportKWH: 1.0,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		clippingCap := calculateSolarClippingCap(ctx, history, timeLoc)
		calib := runCalib(evalTime, history, weather, clippingCap)
		localHour12 := baseTime.In(timeLoc).Hour() // 12:00 UTC
		// Snowy hour 12 should be ignored and interpolated, so its efficiency should remain close to ~0.00112.
		assert.Greater(t, calib.HourlyEffs[localHour12], 0.0008)
	})

	t.Run("ignoring curtailed hours", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 10; h <= 14; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          1000.0,
					TemperatureC: 25.0,
				})

				export := 1.0
				battery := 50.0
				val := 1.0 // scaled down
				if h == 12 {
					export = 0.0
					battery = 100.0
					val = 0.1 // curtailed solar is low
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      val,
					GridExportKWH: export,
					MaxBatterySOC: battery,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		clippingCap := calculateSolarClippingCap(ctx, history, timeLoc)
		calib := runCalib(evalTime, history, weather, clippingCap)
		localHour12 := baseTime.In(timeLoc).Hour() // 12:00 UTC
		// Curtailed hour 12 should be ignored and interpolated, so its efficiency should remain close to ~0.00112.
		assert.Greater(t, calib.HourlyEffs[localHour12], 0.0008)
	})

	t.Run("linear interpolate hours", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 10; h <= 14; h++ {
				if h == 12 {
					continue
				}
				ts := day.Add(time.Duration(h-12) * time.Hour)
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          1000.0,
					TemperatureC: 25.0,
				})

				var val float64
				switch h {
				case 10:
					val = 1.0 // scaled down
				case 11:
					val = 1.2
				case 13:
					val = 1.4
				case 14:
					val = 1.6
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      val,
					GridExportKWH: 1.0,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		clippingCap := calculateSolarClippingCap(ctx, history, timeLoc)
		calib := runCalib(evalTime, history, weather, clippingCap)
		localHour12 := baseTime.In(timeLoc).Hour() // 12:00 UTC
		localHour11 := baseTime.Add(-1 * time.Hour).In(timeLoc).Hour()
		localHour13 := baseTime.Add(1 * time.Hour).In(timeLoc).Hour()
		expectedEff12 := (calib.HourlyEffs[localHour11] + calib.HourlyEffs[localHour13]) / 2.0
		assert.InDelta(t, expectedEff12, calib.HourlyEffs[localHour12], 0.0001)
	})

	t.Run("detect shading", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 10; h <= 14; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          1000.0,
					TemperatureC: 25.0,
				})

				var val float64
				if h == 12 {
					val = 1.0 // shaded (must be > 0.5 to avoid being ignored, and > 0.5 * staticEff to avoid being skipped as outlier)
				} else {
					val = 1.8 // scaled down (<= 2.0 to bypass clipping cap detection)
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      val,
					GridExportKWH: 1.0,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		clippingCap := calculateSolarClippingCap(ctx, history, timeLoc)
		calib := runCalib(evalTime, history, weather, clippingCap)
		localHour12 := baseTime.In(timeLoc).Hour() // 12:00 UTC
		localHour11 := baseTime.Add(-1 * time.Hour).In(timeLoc).Hour()
		// Since it has shading, weight w = 1.0, so the efficiency at hour 12 remains low compared to hour 11.
		// Hour 11 efficiency: ~1.8 / 890.625 = 0.00202
		// Hour 12 efficiency: ~1.0 / 890.625 = 0.00112
		assert.InDelta(t, 0.00112, calib.HourlyEffs[localHour12], 0.0001)
		assert.InDelta(t, 0.00202, calib.HourlyEffs[localHour11], 0.0001)
	})

	t.Run("detect no shading", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 10; h <= 14; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)

				// Solar = irradiance * tempFactor * constantEff
				// Let's use constantEff = 0.0012
				// Since we know tempFactor = 0.890625 for 1000 GTI,
				// Solar = 1000 * 0.890625 * 0.0012 = 1.06875.
				val := 1.06875
				if h == 12 {
					val = 1.05
				}
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          1000.0,
					TemperatureC: 25.0,
				})
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      val,
					GridExportKWH: 1.0,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		clippingCap := calculateSolarClippingCap(ctx, history, timeLoc)
		calib := runCalib(evalTime, history, weather, clippingCap)
		localHour12 := baseTime.In(timeLoc).Hour() // 12:00 UTC
		localHour11 := baseTime.Add(-1 * time.Hour).In(timeLoc).Hour()
		// Since it has no shading, weight w = 0.0, so the efficiencies of all hours are flattened to static efficiency.
		assert.InDelta(t, calib.HourlyEffs[localHour11], calib.HourlyEffs[localHour12], 0.00001)
	})

	t.Run("rejecting too low hours for scale factors", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 10; h <= 14; h++ {
				// Only add hour 12 for the first 2 days (count = 2 < 3)
				if h == 12 && d >= 2 {
					continue
				}
				ts := day.Add(time.Duration(h-12) * time.Hour)
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          1000.0,
					TemperatureC: 25.0,
				})

				var val float64
				switch h {
				case 10:
					val = 1.0
				case 11:
					val = 1.2
				case 12:
					val = 5.0 // Extremely high value, if not rejected would skew efficiency
				case 13:
					val = 1.4
				case 14:
					val = 1.6
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      val,
					GridExportKWH: 1.0,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		clippingCap := calculateSolarClippingCap(ctx, history, timeLoc)
		calib := runCalib(evalTime, history, weather, clippingCap)
		localHour12 := baseTime.In(timeLoc).Hour() // 12:00 UTC
		localHour11 := baseTime.Add(-1 * time.Hour).In(timeLoc).Hour()
		localHour13 := baseTime.Add(1 * time.Hour).In(timeLoc).Hour()

		// Since hour 12 had < 3 points, it should be rejected and interpolated between 11 and 13.
		expectedEff12 := (calib.HourlyEffs[localHour11] + calib.HourlyEffs[localHour13]) / 2.0
		assert.InDelta(t, expectedEff12, calib.HourlyEffs[localHour12], 0.0001)
		// It should not be close to the raw high efficiency of 5.0 / 890.625 ≈ 0.0056
		assert.Less(t, calib.HourlyEffs[localHour12], 0.002)
	})

	t.Run("no global clamping on peak hours", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 10; h <= 14; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          1000.0,
					TemperatureC: 25.0,
				})

				var val float64
				switch h {
				case 10:
					val = 0.85 // low efficiency to pull down staticEff
				case 11:
					val = 0.85
				case 12:
					val = 1.35 // peak efficiency (1.35 / 0.95 = 1.42x staticEff, within 1.5x outlier limit)
				case 13:
					val = 0.85
				case 14:
					val = 0.85
				}
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      val,
					GridExportKWH: 1.0,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		clippingCap := calculateSolarClippingCap(ctx, history, timeLoc)
		calib := runCalib(evalTime, history, weather, clippingCap)
		localHour12 := baseTime.In(timeLoc).Hour() // 12:00 UTC

		// Total Solar = (0.85*4 + 1.35) * 5 = 4.75 * 5 = 23.75
		// Total Denom = 5 * 5 * 890.625 = 22265.625
		// staticEff = 23.75 / 22265.625 ≈ 0.001066
		// Hour 12 raw eff = 1.35 / 890.625 ≈ 0.001515 ≈ 1.42 * staticEff
		staticEff := 23.75 / 22265.625
		assert.Greater(t, calib.HourlyEffs[localHour12], 1.30*staticEff)
	})

	t.Run("retaining low-light morning generation", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 6; h <= 8; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          100.0, // low irradiance
					TemperatureC: 20.0,
				})
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      0.08, // low-light morning generation > 0.02 kWh
					GridExportKWH: 0.08,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		calib := runCalib(evalTime, history, weather, 0)
		localHour6 := baseTime.Add(-6 * time.Hour).In(timeLoc).Hour()
		// Low-light morning efficiency should be learned (~0.08 / 100 = 0.0008), not zeroed or ignored
		assert.Greater(t, calib.HourlyEffs[localHour6], 0.0005)
	})

	t.Run("ignoring clipped hours in hourly scale factors", func(t *testing.T) {
		history := []types.EnergyStats{}
		weatherHours := []types.HourlyWeather{}
		// Unclipped hours 10, 11, 13, 14 have GTI=500 and Solar=5.0 (eff ~ 0.01)
		// Hour 12 has GTI=1000 and is clipped at 6.0 (clippingCap = 6.0), so its raw eff would be depressed (~0.0067)
		for d := 0; d < 5; d++ {
			day := baseTime.AddDate(0, 0, d)
			for h := 10; h <= 14; h++ {
				ts := day.Add(time.Duration(h-12) * time.Hour)
				gti := 500.0
				solar := 5.0
				if h == 12 {
					gti = 1000.0
					solar = 6.0 // clipped at 6.0 kWh
				}
				weatherHours = append(weatherHours, types.HourlyWeather{
					TSHourStart:  ts,
					GTI:          gti,
					TemperatureC: 25.0,
				})
				history = append(history, types.EnergyStats{
					TSHourStart:   ts,
					SolarKWH:      solar,
					GridExportKWH: 1.0,
				})
			}
		}
		weather := []types.Weather{{ForecastHours: weatherHours}}
		calib := runCalib(evalTime, history, weather, 6.0)
		localHour11 := baseTime.Add(-1 * time.Hour).In(timeLoc).Hour()
		localHour12 := baseTime.In(timeLoc).Hour()
		// Because hour 12 is marked isClipped in buildHistoricalCache and denom*staticEff > clippingCap,
		// it is excluded from per-hour calibration and interpolated between hours 11 and 13 (~0.0105),
		// rather than being dragged down to 6.0 / (1000 * 0.890625) = 0.0067.
		assert.InDelta(t, calib.HourlyEffs[localHour11], calib.HourlyEffs[localHour12], 0.0005)
		assert.Greater(t, calib.HourlyEffs[localHour12], 0.009)
	})
}

func TestCalculateSimilarityEfficiency(t *testing.T) {
	timeLoc := time.UTC
	now := time.Date(2024, 6, 15, 12, 0, 0, 0, time.UTC)
	localHour := 9
	getIrr := func(hw types.HourlyWeather) float64 { return hw.GTI }

	t.Run("3-hour minimum threshold fallback", func(t *testing.T) {
		weatherByHour := make(map[int64]types.HourlyWeather)
		statsByTs := make(map[int64]types.EnergyStats)

		// Create only 2 matching historical days for hour 9 (count = 2 < 3)
		for d := 1; d <= 2; d++ {
			ts := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts] = types.HourlyWeather{TSHourStart: time.Unix(ts, 0), GTI: 400.0, TemperatureC: 25.0}
			statsByTs[ts] = types.EnergyStats{TSHourStart: time.Unix(ts, 0), SolarKWH: 3.0, GridExportKWH: 3.0}
		}

		cacheByHour, _ := buildHistoricalCache(now, timeLoc, weatherByHour, statsByTs, 0.0, getIrr)
		fallbackEff := 0.0080
		assert.Equal(t, fallbackEff, calculateSimilarityEfficiency(forecastSimilarityTarget{gti: 400.0, diffuseFrac: -1}, nil, localHour, 0.0080, fallbackEff))
		eff := calculateSimilarityEfficiency(forecastSimilarityTarget{gti: 400.0, diffuseFrac: -1}, &cacheByHour, localHour, 0.0080, fallbackEff)
		// Should fall back because count = 2 < 3
		assert.Equal(t, fallbackEff, eff)

		// Add a 3rd historical day (count = 3 >= 3)
		ts3 := now.AddDate(0, 0, -3).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
		weatherByHour[ts3] = types.HourlyWeather{TSHourStart: time.Unix(ts3, 0), GTI: 400.0, TemperatureC: 25.0}
		statsByTs[ts3] = types.EnergyStats{TSHourStart: time.Unix(ts3, 0), SolarKWH: 3.0, GridExportKWH: 3.0}

		cacheByHour3, _ := buildHistoricalCache(now, timeLoc, weatherByHour, statsByTs, 0.0, getIrr)
		eff3 := calculateSimilarityEfficiency(forecastSimilarityTarget{gti: 400.0, diffuseFrac: -1}, &cacheByHour3, localHour, 0.0080, fallbackEff)
		// Should calculate weighted efficiency (not fallback)
		assert.NotEqual(t, fallbackEff, eff3)
		assert.InDelta(t, 0.00784, eff3, 0.0005)
	})

	t.Run("weighting for similar irradiance", func(t *testing.T) {
		weatherByHour := make(map[int64]types.HourlyWeather)
		statsByTs := make(map[int64]types.EnergyStats)

		// Target forecast is 200 W/m² (cloudy morning)
		forecastIrr := 200.0

		// Add 3 historical days with irr = 200 W/m² (solar = 0.5 kWh, eff ≈ 0.0025)
		for d := 1; d <= 3; d++ {
			ts := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts] = types.HourlyWeather{TSHourStart: time.Unix(ts, 0), GTI: 200.0, TemperatureC: 25.0}
			statsByTs[ts] = types.EnergyStats{TSHourStart: time.Unix(ts, 0), SolarKWH: 0.5, GridExportKWH: 0.5}
		}
		// Add 3 historical days with irr = 800 W/m² (clear sky, solar = 7.0 kWh, eff ≈ 0.0098)
		for d := 4; d <= 6; d++ {
			ts := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts] = types.HourlyWeather{TSHourStart: time.Unix(ts, 0), GTI: 800.0, TemperatureC: 25.0}
			statsByTs[ts] = types.EnergyStats{TSHourStart: time.Unix(ts, 0), SolarKWH: 7.0, GridExportKWH: 7.0}
		}

		cacheByHour, _ := buildHistoricalCache(now, timeLoc, weatherByHour, statsByTs, 0.0, getIrr)
		eff := calculateSimilarityEfficiency(forecastSimilarityTarget{gti: forecastIrr, diffuseFrac: -1}, &cacheByHour, localHour, 0.0050, 0.0050)
		// Should be dominated by the 200 W/m² points (eff ~ 0.0025), isolating clear sky (0.0098)
		assert.Less(t, eff, 0.0040)
	})

	t.Run("weighting for cloud cover similarity", func(t *testing.T) {
		weatherByHour := make(map[int64]types.HourlyWeather)
		statsByTs := make(map[int64]types.EnergyStats)

		// 3 historical days with 0% cloud (clear sky, solar = 6.0 kWh)
		for d := 1; d <= 3; d++ {
			ts := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts] = types.HourlyWeather{TSHourStart: time.Unix(ts, 0), GTI: 500.0, CloudCoverPercent: 0.0, TemperatureC: 25.0}
			statsByTs[ts] = types.EnergyStats{TSHourStart: time.Unix(ts, 0), SolarKWH: 6.0, GridExportKWH: 6.0}
		}
		// 3 historical days with 90% cloud (overcast sky, solar = 3.0 kWh)
		for d := 4; d <= 6; d++ {
			ts := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts] = types.HourlyWeather{TSHourStart: time.Unix(ts, 0), GTI: 500.0, CloudCoverPercent: 90.0, TemperatureC: 25.0}
			statsByTs[ts] = types.EnergyStats{TSHourStart: time.Unix(ts, 0), SolarKWH: 3.0, GridExportKWH: 3.0}
		}

		cacheByHour, _ := buildHistoricalCache(now, timeLoc, weatherByHour, statsByTs, 0.0, getIrr)

		// When forecasting a clear hour (Cloud = 0%), it should selectively match clear historical days (higher eff)
		effClear := calculateSimilarityEfficiency(forecastSimilarityTarget{gti: 500.0, cloudCover: 0.0, diffuseFrac: -1}, &cacheByHour, localHour, 0.010, 0.010)

		// When forecasting an overcast hour (Cloud = 90%), it should selectively match overcast historical days (lower eff)
		effOvercast := calculateSimilarityEfficiency(forecastSimilarityTarget{gti: 500.0, cloudCover: 90.0, diffuseFrac: -1}, &cacheByHour, localHour, 0.010, 0.010)

		assert.Greater(t, effClear, effOvercast)
		assert.InDelta(t, 0.013, effClear, 0.002)
		assert.InDelta(t, 0.007, effOvercast, 0.002)
	})

	t.Run("recency decay weighting", func(t *testing.T) {
		weatherByHour := make(map[int64]types.HourlyWeather)
		statsByTs := make(map[int64]types.EnergyStats)

		// 3 Recent points (1-3 days old) with lower efficiency (solar = 2.0)
		for d := 1; d <= 3; d++ {
			ts := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts] = types.HourlyWeather{TSHourStart: time.Unix(ts, 0), GTI: 500.0, TemperatureC: 25.0}
			statsByTs[ts] = types.EnergyStats{TSHourStart: time.Unix(ts, 0), SolarKWH: 2.0, GridExportKWH: 2.0}
		}
		// 3 Older points (12-14 days old) with higher efficiency (solar = 5.0)
		for d := 12; d <= 14; d++ {
			ts := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts] = types.HourlyWeather{TSHourStart: time.Unix(ts, 0), GTI: 500.0, TemperatureC: 25.0}
			statsByTs[ts] = types.EnergyStats{TSHourStart: time.Unix(ts, 0), SolarKWH: 5.0, GridExportKWH: 5.0}
		}

		cacheByHour, _ := buildHistoricalCache(now, timeLoc, weatherByHour, statsByTs, 0.0, getIrr)
		eff := calculateSimilarityEfficiency(forecastSimilarityTarget{gti: 500.0, diffuseFrac: -1}, &cacheByHour, localHour, 0.0070, 0.0070)
		// Because recent points have weight 0.95^1..3 vs older points 0.95^12..14 (~0.50),
		// eff should be closer to recent efficiency (2.0 / (500*0.8906) ≈ 0.00449) than older (0.0112)
		assert.Less(t, eff, 0.0070)
	})

	t.Run("outlier rejection and low irradiance threshold", func(t *testing.T) {
		weatherByHour := make(map[int64]types.HourlyWeather)
		statsByTs := make(map[int64]types.EnergyStats)
		staticEff := 0.0080

		// Add 3 valid low-irradiance points (150 W/m², solar = 0.15 kWh -> eff = 0.00112 > 0.1 * staticEff)
		for d := 1; d <= 3; d++ {
			ts := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts] = types.HourlyWeather{TSHourStart: time.Unix(ts, 0), GTI: 150.0, TemperatureC: 25.0}
			statsByTs[ts] = types.EnergyStats{TSHourStart: time.Unix(ts, 0), SolarKWH: 0.15, GridExportKWH: 0.15}
		}
		// Add 1 extreme outlier point (solar = 30.0 kWh -> eff > 1.5 * staticEff)
		tsOutlier := now.AddDate(0, 0, -4).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
		weatherByHour[tsOutlier] = types.HourlyWeather{TSHourStart: time.Unix(tsOutlier, 0), GTI: 150.0, TemperatureC: 25.0}
		statsByTs[tsOutlier] = types.EnergyStats{TSHourStart: time.Unix(tsOutlier, 0), SolarKWH: 30.0, GridExportKWH: 30.0}

		cacheByHour, _ := buildHistoricalCache(now, timeLoc, weatherByHour, statsByTs, 0.0, getIrr)
		eff := calculateSimilarityEfficiency(forecastSimilarityTarget{gti: 150.0, diffuseFrac: -1}, &cacheByHour, localHour, staticEff, staticEff)
		// The 30.0 kWh outlier must be rejected, keeping eff near low-irradiance value (~0.00112)
		assert.Less(t, eff, 0.0030)
	})

	t.Run("skipping curtailed hours", func(t *testing.T) {
		weatherByHour := make(map[int64]types.HourlyWeather)
		statsByTs := make(map[int64]types.EnergyStats)

		// 3 Curtailed days (export <= 0.1 and SOC >= 98.0)
		for d := 1; d <= 3; d++ {
			ts := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts] = types.HourlyWeather{TSHourStart: time.Unix(ts, 0), GTI: 500.0, TemperatureC: 25.0}
			statsByTs[ts] = types.EnergyStats{
				TSHourStart:   time.Unix(ts, 0),
				SolarKWH:      0.1,
				GridExportKWH: 0.0,
				MaxBatterySOC: 100.0,
			}
		}

		cacheByHour, _ := buildHistoricalCache(now, timeLoc, weatherByHour, statsByTs, 0.0, getIrr)
		fallbackEff := 0.0080
		eff := calculateSimilarityEfficiency(forecastSimilarityTarget{gti: 500.0, diffuseFrac: -1}, &cacheByHour, localHour, 0.0080, fallbackEff)
		// Since all 3 points were curtailed and skipped, count = 0 < 3 -> returns fallbackEff
		assert.Equal(t, fallbackEff, eff)
	})

	t.Run("skipping DC-coupled home-load-matching curtailed hours when SOC < 98%", func(t *testing.T) {
		weatherByHour := make(map[int64]types.HourlyWeather)
		statsByTs := make(map[int64]types.EnergyStats)

		// 5 unconstrained hours at hour 12 (GTI=800, SolarKWH=6.0 -> eff ≈ 0.0084)
		for d := 1; d <= 5; d++ {
			ts12 := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(12 * time.Hour).Unix()
			weatherByHour[ts12] = types.HourlyWeather{TSHourStart: time.Unix(ts12, 0), GTI: 800.0, TemperatureC: 25.0}
			statsByTs[ts12] = types.EnergyStats{
				TSHourStart:   time.Unix(ts12, 0),
				SolarKWH:      6.0,
				HomeKWH:       1.5,
				GridExportKWH: 4.5,
				MaxBatterySOC: 80.0,
			}
		}

		// 3 DC-throttled hours at localHour (hour 9) where MaxBatterySOC is 85% (< 98%),
		// GridExportKWH == 0, GridImportKWH == 0, BatteryChargedKWH == 0.1, and SolarKWH matches HomeKWH (0.8 kWh at GTI=600 -> eff ≈ 0.0014 < 0.65 * refEff)
		for d := 1; d <= 3; d++ {
			ts9 := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts9] = types.HourlyWeather{TSHourStart: time.Unix(ts9, 0), GTI: 600.0, TemperatureC: 25.0}
			statsByTs[ts9] = types.EnergyStats{
				TSHourStart:       time.Unix(ts9, 0),
				SolarKWH:          0.80,
				HomeKWH:           0.75,
				BatteryChargedKWH: 0.10,
				BatteryUsedKWH:    0.05,
				GridExportKWH:     0.0,
				GridImportKWH:     0.0,
				MaxBatterySOC:     85.0,
			}
		}

		cacheByHour, _ := buildHistoricalCache(now, timeLoc, weatherByHour, statsByTs, 0.0, getIrr)
		for _, pt := range cacheByHour[localHour] {
			assert.False(t, pt.isValid, "DC-throttled hour matching home load with low efficiency should be marked invalid")
		}
		fallbackEff := 0.0084
		eff := calculateSimilarityEfficiency(forecastSimilarityTarget{gti: 600.0, diffuseFrac: -1}, &cacheByHour, localHour, 0.0084, fallbackEff)
		assert.Equal(t, fallbackEff, eff)
	})

	t.Run("skipping clipped hours", func(t *testing.T) {
		weatherByHour := make(map[int64]types.HourlyWeather)
		statsByTs := make(map[int64]types.EnergyStats)

		// 3 Clipped days at GTI=1000, SolarKWH=5.0 with clippingCap=5.0 (eff ≈ 0.0056 < staticEff 0.0090)
		for d := 1; d <= 3; d++ {
			ts := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts] = types.HourlyWeather{TSHourStart: time.Unix(ts, 0), GTI: 1000.0, TemperatureC: 25.0}
			statsByTs[ts] = types.EnergyStats{
				TSHourStart:   time.Unix(ts, 0),
				SolarKWH:      5.0,
				GridExportKWH: 5.0,
			}
		}

		cacheByHour, _ := buildHistoricalCache(now, timeLoc, weatherByHour, statsByTs, 5.0, getIrr)
		fallbackEff := 0.0090
		eff := calculateSimilarityEfficiency(forecastSimilarityTarget{gti: 1000.0, diffuseFrac: -1}, &cacheByHour, localHour, 0.0090, fallbackEff)
		// Since all 3 points were clipped (eff < staticEff) and skipped, returns fallbackEff
		assert.Equal(t, fallbackEff, eff)
	})

	t.Run("similar cloud cover count threshold", func(t *testing.T) {
		weatherByHour := make(map[int64]types.HourlyWeather)
		statsMap := make(map[int64]types.EnergyStats)

		// Target hour 9 has 2 clear days (0% cloud, eff ≈ 0.0096, validCount = 2 < 3 -> eff9 == 0)
		for d := 1; d <= 2; d++ {
			ts9 := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
			weatherByHour[ts9] = types.HourlyWeather{TSHourStart: time.Unix(ts9, 0), GTI: 500.0, CloudCoverPercent: 0.0, TemperatureC: 25.0}
			statsMap[ts9] = types.EnergyStats{TSHourStart: time.Unix(ts9, 0), SolarKWH: 4.5, GridExportKWH: 4.5}
		}
		// Adjacent hour 10 (±1h) has 1 moderately cloudy day (70% cloud, within 25% of 90%, eff ≈ 0.0063 -> validCount = 3 >= 3, eff1 > 0.0060, count1 = 1 < 3)
		ts10 := now.AddDate(0, 0, -3).Truncate(24 * time.Hour).Add(10 * time.Hour).Unix()
		weatherByHour[ts10] = types.HourlyWeather{TSHourStart: time.Unix(ts10, 0), GTI: 500.0, CloudCoverPercent: 70.0, TemperatureC: 25.0}
		statsMap[ts10] = types.EnergyStats{TSHourStart: time.Unix(ts10, 0), SolarKWH: 3.0, GridExportKWH: 3.0}

		// Hour 11 (±2h) has 2 heavy overcast days (90% cloud, eff ≈ 0.0038 -> count2 = 3 >= 3)
		for d := 4; d <= 5; d++ {
			ts11 := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(11 * time.Hour).Unix()
			weatherByHour[ts11] = types.HourlyWeather{TSHourStart: time.Unix(ts11, 0), GTI: 500.0, CloudCoverPercent: 90.0, TemperatureC: 25.0}
			statsMap[ts11] = types.EnergyStats{TSHourStart: time.Unix(ts11, 0), SolarKWH: 1.8, GridExportKWH: 1.8}
		}

		cacheByHour, _ := buildHistoricalCache(now, timeLoc, weatherByHour, statsMap, 0.0, getIrr)
		// ±1h has 3 total valid samples (eff1 > 0.0060) but only 1 similar-cloud sample (count1 = 1 < 3),
		// so calculateSimilarityEfficiency must expand to ±2h (count2 = 3 >= 3) where overcast samples dominate.
		target90 := forecastSimilarityTarget{gti: 500.0, cloudCover: 90.0, diffuseFrac: -1}
		eff1, count1 := computeSimilarityEfficiency(target90, cacheByHour[9], 0.0070, cacheByHour[10])
		assert.Equal(t, 1, count1)
		assert.Greater(t, eff1, 0.0060)

		eff2, count2 := computeSimilarityEfficiency(target90, cacheByHour[9], 0.0070, cacheByHour[10], cacheByHour[11])
		assert.Equal(t, 3, count2)

		eff := calculateSimilarityEfficiency(target90, &cacheByHour, 9, 0.0070, 0.0080)
		assert.Equal(t, eff2, eff)
		assert.Less(t, eff, 0.0048)
	})

	t.Run("adjacent hours fallback when current hour has insufficient samples", func(t *testing.T) {
		weatherByHour := make(map[int64]types.HourlyWeather)
		statsByTs := make(map[int64]types.EnergyStats)

		// Hour 9 only has 1 overcast sample (count = 1 < 3)
		ts9 := now.AddDate(0, 0, -1).Truncate(24 * time.Hour).Add(9 * time.Hour).Unix()
		weatherByHour[ts9] = types.HourlyWeather{TSHourStart: time.Unix(ts9, 0), GTI: 200.0, CloudCoverPercent: 85.0, TemperatureC: 20.0}
		statsByTs[ts9] = types.EnergyStats{TSHourStart: time.Unix(ts9, 0), SolarKWH: 0.5, GridExportKWH: 0.5}

		// Adjacent hour 10 has 3 overcast samples with low cloudy efficiency (~0.0025)
		for d := 1; d <= 3; d++ {
			ts10 := now.AddDate(0, 0, -d).Truncate(24 * time.Hour).Add(10 * time.Hour).Unix()
			weatherByHour[ts10] = types.HourlyWeather{TSHourStart: time.Unix(ts10, 0), GTI: 200.0, CloudCoverPercent: 85.0, TemperatureC: 20.0}
			statsByTs[ts10] = types.EnergyStats{TSHourStart: time.Unix(ts10, 0), SolarKWH: 0.5, GridExportKWH: 0.5}
		}

		cacheByHour, _ := buildHistoricalCache(now, timeLoc, weatherByHour, statsByTs, 0.0, getIrr)
		clearSkyFallbackEff := 0.0080
		staticEff := 0.0050

		// Target hour 9 alone has only 1 sample, but calculateSimilarityEfficiency automatically falls back to adjacent hour 10
		target85 := forecastSimilarityTarget{gti: 200.0, cloudCover: 85.0, diffuseFrac: -1}
		effWithFallback := calculateSimilarityEfficiency(target85, &cacheByHour, 9, staticEff, clearSkyFallbackEff)
		assert.NotEqual(t, clearSkyFallbackEff, effWithFallback)
		assert.InDelta(t, 0.0025, effWithFallback, 0.0005)

		// When neither target hour nor adjacent hours have enough samples (e.g. hour 15 where ±1, ±2 have 0 samples), falls back to clearSkyFallbackEff
		effNoAdjacent := calculateSimilarityEfficiency(target85, &cacheByHour, 15, staticEff, clearSkyFallbackEff)
		assert.Equal(t, clearSkyFallbackEff, effNoAdjacent)
	})
}

func BenchmarkCalculateWeatherSolar(b *testing.B) {
	silentLogger := slog.New(slog.NewTextHandler(io.Discard, &slog.HandlerOptions{Level: slog.LevelDebug}))
	ctx := log.With(context.Background(), silentLogger)

	fileBytes, err := energyHistoryFS.ReadFile("testdata/energy_history/site2_mid-summer.json")
	if err != nil {
		b.Fatalf("failed to read energy history fixture: %v", err)
	}
	var dataset EnergyHistoryDataset
	if err := json.Unmarshal(fileBytes, &dataset); err != nil {
		b.Fatalf("failed to unmarshal energy history fixture: %v", err)
	}

	fileLoc, err := time.LoadLocation(dataset.TimeZone)
	if err != nil {
		b.Fatalf("failed to load timezone: %v", err)
	}

	var allHours []types.EnergyStats
	for _, day := range dataset.EnergyHistory {
		for _, h := range day.Hourly {
			if !h.TSHourStart.IsZero() {
				allHours = append(allHours, h)
			}
		}
	}
	sort.Slice(allHours, func(i, j int) bool {
		return allHours[i].TSHourStart.Before(allHours[j].TSHourStart)
	})

	simEndLocal := dataset.SimEnd.In(fileLoc)
	dayStart := time.Date(simEndLocal.Year(), simEndLocal.Month(), simEndLocal.Day(), 0, 0, 0, 0, fileLoc).AddDate(0, 0, -1)
	now := time.Date(dayStart.Year(), dayStart.Month(), dayStart.Day(), 14, 0, 0, 0, fileLoc)
	histWindowStart := dayStart.AddDate(0, 0, -35)
	weatherWindowEnd := dayStart.AddDate(0, 0, 2)

	var histSlice []types.EnergyStats
	for _, h := range allHours {
		if !h.TSHourStart.Before(histWindowStart) && h.TSHourStart.Before(now) {
			histSlice = append(histSlice, h)
		}
	}
	var weatherSlice []types.Weather
	for _, w := range dataset.WeatherHistory {
		if !w.TSDayStart.Before(histWindowStart) && w.TSDayStart.Before(weatherWindowEnd) {
			weatherSlice = append(weatherSlice, w)
		}
	}
	if len(weatherSlice) == 0 || len(histSlice) == 0 {
		b.Fatalf("unexpected empty benchmark slice: hist=%d weather=%d", len(histSlice), len(weatherSlice))
	}

	locInfo := types.SiteLocation{
		Latitude:  weatherSlice[0].Latitude,
		Longitude: weatherSlice[0].Longitude,
	}

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, _ = CalculateWeatherSolar(ctx, now, histSlice, weatherSlice, locInfo)
	}
}
