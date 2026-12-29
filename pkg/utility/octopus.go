package utility

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/levenlabs/go-lflag"
	"github.com/raterudder/raterudder/pkg/common"
	"github.com/raterudder/raterudder/pkg/log"
	"github.com/raterudder/raterudder/pkg/storage"
	"github.com/raterudder/raterudder/pkg/types"
)

// Tariff Audit Metadata
// - Provider(s): octopus (Octopus Energy (UK))
// - Official Sources:
//   - https://api.octopus.energy/v1/products/?brand=OCTOPUS_ENERGY&is_business=false
//   - https://api.octopus.energy/v1/products/FLUX-IMPORT-23-02-14/ & https://api.octopus.energy/v1/products/FLUX-EXPORT-23-02-14/ (Octopus Flux Import & Export, revised eff. 2026-10-19)
//   - https://api.octopus.energy/v1/products/INTELLI-FLUX-IMPORT-23-07-14/ & https://api.octopus.energy/v1/graphql/ (Intelligent Octopus Flux Import & INTELLI-FLUX-EXPORT-23-07-14 1:1 parity)
//   - https://api.octopus.energy/v1/products/GO-VAR-22-10-14/, https://api.octopus.energy/v1/products/GO-FIX-12M-26-10-30/, & https://api.octopus.energy/v1/products/GO-FIX-12M-26-12-12/ (Octopus Go Flexible & 12M Fixed)
//   - https://api.octopus.energy/v1/products/IOG-SMB-VAR-26-11-04/, https://api.octopus.energy/v1/products/IOG-SMB-VAR-26-10-29/, https://api.octopus.energy/v1/products/IOG-SMB-FIX-12M-26-11-11/, https://api.octopus.energy/v1/products/IOG-SMB-FIX-12M-26-12-12/, https://api.octopus.energy/v1/products/INTELLI-VAR-24-10-29/, & https://api.octopus.energy/v1/products/INTELLI-VAR-22-10-14/ (Intelligent Octopus Go Flexible, Max, 12M Fixed, Legacy Oct 2024, & pre-2026-11-04 historical)
//   - https://api.octopus.energy/v1/products/COSY-22-12-08/, https://api.octopus.energy/v1/products/COSY-FIX-12M-26-10-30/, https://api.octopus.energy/v1/products/COSY-FIX-12M-26-12-12/, & https://api.octopus.energy/v1/products/COSY-FIX-12M-26-12-23/ (Cosy Octopus Flexible & 12M Fixed)
//   - https://api.octopus.energy/v1/products/OUTGOING-VAR-24-10-26/, https://api.octopus.energy/v1/products/OUTGOING-PRIME-FIX-12M-26-06-23/, https://api.octopus.energy/v1/products/OUTGOING-PRIME-FIX-12M-26-12-19/, & https://api.octopus.energy/v1/products/AGILE-OUTGOING-19-05-13/ (Outgoing Octopus 12p/15p, Prime Outgoing, & live Agile Outgoing)
// - Effective Window: 2026-10-01 through until superseded (Octopus Flux revised 2026-10-19; Outgoing Octopus 12p effective 2026-03-01; IOG flexible revised 2026-11-04; Go/IOG/Cosy 12M Fixed revised 2026-12-12; Prime Outgoing revised 2026-12-19; Cosy 12M Fixed revised 2026-12-23)
// - Revision Cadence: Quarterly (Jan 1, Apr 1, Jul 1, Oct 1 Ofgem Price Cap) & Half-Hourly (Live Agile Outgoing REST API)
// - Next Audit Due: 2027-01-05 (Check Q1 2027 Ofgem price cap revisions effective Jan 1, 2027 across GSP regions _A through _P)
// - Last Verified: 2026-12-28
// - Modeling Notes: Unit rates are stored in GBP/kWh (£/kWh in DollarsPerKWH fields) inclusive of 5% UK domestic VAT; daily standing charges (p/day) are excluded from volumetric periods; pre-2026-10-19 Octopus Flux, pre-2026-11-04 Intelligent Octopus Go (INTELLI-VAR-22-10-14), pre-2026-12-12 Go/IOG/Cosy 12M Fixed, pre-2026-12-19 Prime Outgoing, and pre-2026-12-23 Cosy 12M Fixed (COSY-FIX-12M-26-12-12) rates are preserved for historical continuity; Intelligent Octopus Flux models 1:1 import and SeparateGenerationCredit export parity (16:00-19:00 Peak, 00:00-16:00 and 19:00-24:00 Standard); Outgoing export defaults to 12p/kWh (OUTGOING-VAR-24-10-26) while retaining 15p/kWh fixed, Prime Outgoing (18p/9p eff. 2026-12-19), live Agile Outgoing, and No Export options.
//
// Octopus Energy REST API Reference:
// Base URL: https://api.octopus.energy/v1/products/
// Tariff Code Format: E-1R-{PRODUCT_CODE}-{REGION_LETTER} (e.g. E-1R-AGILE-OUTGOING-19-05-13-C for London)

const (
	defaultOctopusAPIURL        = "https://api.octopus.energy/v1"
	octopusAgileOutgoingProduct = "AGILE-OUTGOING-19-05-13"
	maxOctopusErrorBodyBytes    = 512

	// National Outgoing Octopus export credit rates (£/kWh).
	octopusOutgoing12pDollarsPerKWH            = 0.1200 // OUTGOING-VAR-24-10-26 (effective 2026-03-01)
	octopusOutgoing15pDollarsPerKWH            = 0.1500 // Legacy / fixed 15p Outgoing Octopus
	octopusPrimeExportPeakDollarsPerKWH        = 0.1600 // OUTGOING-PRIME-FIX-12M-26-06-23 Peak (16:00-19:00, pre-2026-12-19)
	octopusPrimeExportDec2026PeakDollarsPerKWH = 0.1800 // OUTGOING-PRIME-FIX-12M-26-12-19 Peak (16:00-19:00, eff. 2026-12-19)
	octopusPrimeExportOffPeakDollarsPerKWH     = 0.0900 // OUTGOING-PRIME-FIX-12M-26-06-23 & OUTGOING-PRIME-FIX-12M-26-12-19 Off-Peak

	// National overnight off-peak import unit rates (£/kWh inc. 5% VAT).
	octopusGoFixedOffPeakDollarsPerKWH         = 0.0940 // GO-FIX-12M-26-10-30 (00:30-05:30, pre-2026-12-12)
	octopusGoFixedDec2026OffPeakDollarsPerKWH  = 0.0950 // GO-FIX-12M-26-12-12 (00:30-05:30, eff. 2026-12-12)
	octopusIOGFlexibleOffPeakDollarsPerKWH     = 0.0990 // IOG-SMB-VAR-26-11-04 (23:30-05:30)
	octopusIOGMaxOffPeakDollarsPerKWH          = 0.0650 // IOG-SMB-VAR-26-10-29 (23:30-05:30)
	octopusIOGFixedOffPeakDollarsPerKWH        = 0.0790 // IOG-SMB-FIX-12M-26-11-11 (23:30-05:30, pre-2026-12-12)
	octopusIOGFixedDec2026OffPeakDollarsPerKWH = 0.0820 // IOG-SMB-FIX-12M-26-12-12 (23:30-05:30, eff. 2026-12-12)
	octopusIOGLegacyOffPeakDollarsPerKWH       = 0.0660 // INTELLI-VAR-24-10-29 (23:30-05:30)
)

type octopusRateConfig struct {
	RegionCode string

	// Pre-2026-10-19 Octopus Flux rates preserved for historical continuity.
	ImportPeakRate     float64
	ImportOffPeakRate  float64
	ImportStandardRate float64

	ExportPeakRate     float64
	ExportOffPeakRate  float64
	ExportStandardRate float64

	// Q4 2026 Octopus Flux rates (FLUX-IMPORT-23-02-14 & FLUX-EXPORT-23-02-14, eff. 2026-10-19).
	FluxImportStandardDollarsPerKWH float64
	FluxImportPeakDollarsPerKWH     float64
	FluxImportOffPeakDollarsPerKWH  float64

	FluxExportStandardDollarsPerKWH float64
	FluxExportPeakDollarsPerKWH     float64
	FluxExportOffPeakDollarsPerKWH  float64

	// Q4 2026 Intelligent Octopus Flux 1:1 import/export parity rates
	// (INTELLI-FLUX-IMPORT-23-07-14 & INTELLI-FLUX-EXPORT-23-07-14).
	IntelliFluxStandardDollarsPerKWH float64
	IntelliFluxPeakDollarsPerKWH     float64

	// Octopus Go Flexible (GO-VAR-22-10-14) & 12M Fixed (GO-FIX-12M-26-10-30 / GO-FIX-12M-26-12-12).
	GoPeakRate                      float64
	GoOffPeakRate                   float64
	GoFixedPeakDollarsPerKWH        float64 // GO-FIX-12M-26-10-30 (pre-2026-12-12)
	GoFixedDec2026PeakDollarsPerKWH float64 // GO-FIX-12M-26-12-12 (eff. 2026-12-12)

	// Pre-2026-11-04 Intelligent Octopus Go rates (INTELLI-VAR-22-10-14) preserved for historical continuity.
	IOGPeakRate    float64
	IOGOffPeakRate float64

	// Intelligent Octopus Go Q4 2026 regional day/peak rates (£/kWh inc. 5% VAT).
	IOGFlexiblePeakDollarsPerKWH     float64 // IOG-SMB-VAR-26-11-04
	IOGMaxPeakDollarsPerKWH          float64 // IOG-SMB-VAR-26-10-29
	IOGFixedPeakDollarsPerKWH        float64 // IOG-SMB-FIX-12M-26-11-11 (pre-2026-12-12)
	IOGFixedDec2026PeakDollarsPerKWH float64 // IOG-SMB-FIX-12M-26-12-12 (eff. 2026-12-12)
	IOGLegacyPeakDollarsPerKWH       float64 // INTELLI-VAR-24-10-29

	// Cosy Octopus Flexible (COSY-22-12-08) & 12M Fixed (COSY-FIX-12M-26-10-30 / COSY-FIX-12M-26-12-12 / COSY-FIX-12M-26-12-23).
	CosyPeakRate     float64
	CosyOffPeakRate  float64
	CosyStandardRate float64

	CosyFixedPeakRate                       float64 // COSY-FIX-12M-26-10-30 (pre-2026-12-12)
	CosyFixedOffPeakRate                    float64 // COSY-FIX-12M-26-10-30 (pre-2026-12-12)
	CosyFixedStandardRate                   float64 // COSY-FIX-12M-26-10-30 (pre-2026-12-12)
	CosyFixedDec2026PeakDollarsPerKWH       float64 // COSY-FIX-12M-26-12-12 (2026-12-12 to 2026-12-23)
	CosyFixedDec2026OffPeakDollarsPerKWH    float64 // COSY-FIX-12M-26-12-12 (2026-12-12 to 2026-12-23)
	CosyFixedDec2026StandardDollarsPerKWH   float64 // COSY-FIX-12M-26-12-12 (2026-12-12 to 2026-12-23)
	CosyFixedDec2026V2PeakDollarsPerKWH     float64 // COSY-FIX-12M-26-12-23 (eff. 2026-12-23)
	CosyFixedDec2026V2OffPeakDollarsPerKWH  float64 // COSY-FIX-12M-26-12-23 (eff. 2026-12-23)
	CosyFixedDec2026V2StandardDollarsPerKWH float64 // COSY-FIX-12M-26-12-23 (eff. 2026-12-23)
}

// octopusRates stores unit rates in base currency (£/kWh inc. 5% VAT, e.g. 0.2450 = 24.5p/kWh)
// indexed by the 14 UK distribution network (DNO / PES / GSP) regions A through P.
var octopusRates = map[string]octopusRateConfig{
	"eastern": { // PES A / DNO 10
		RegionCode:                              "A",
		ImportStandardRate:                      0.2429,
		ImportPeakRate:                          0.3401,
		ImportOffPeakRate:                       0.1458,
		ExportStandardRate:                      0.1011,
		ExportPeakRate:                          0.2932,
		ExportOffPeakRate:                       0.0499,
		FluxImportStandardDollarsPerKWH:         0.267930,
		FluxImportPeakDollarsPerKWH:             0.374090,
		FluxImportOffPeakDollarsPerKWH:          0.161769,
		FluxExportStandardDollarsPerKWH:         0.111216,
		FluxExportPeakDollarsPerKWH:             0.303317,
		FluxExportOffPeakDollarsPerKWH:          0.047216,
		IntelliFluxStandardDollarsPerKWH:        0.242653,
		IntelliFluxPeakDollarsPerKWH:            0.303317,
		GoPeakRate:                              0.3471,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.383917,
		GoFixedDec2026PeakDollarsPerKWH:         0.386665,
		IOGPeakRate:                             0.2896,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.344638,
		IOGMaxPeakDollarsPerKWH:                 0.386245,
		IOGFixedPeakDollarsPerKWH:               0.405800,
		IOGFixedDec2026PeakDollarsPerKWH:        0.420215,
		IOGLegacyPeakDollarsPerKWH:              0.362940,
		CosyStandardRate:                        0.2882,
		CosyPeakRate:                            0.4322,
		CosyOffPeakRate:                         0.1413,
		CosyFixedStandardRate:                   0.3276,
		CosyFixedPeakRate:                       0.4913,
		CosyFixedOffPeakRate:                    0.1607,
		CosyFixedDec2026StandardDollarsPerKWH:   0.335134,
		CosyFixedDec2026PeakDollarsPerKWH:       0.502650,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.164373,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.334154,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.501231,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.163869,
	},
	"east_midlands": { // PES B / DNO 11
		RegionCode:                              "B",
		ImportStandardRate:                      0.2306,
		ImportPeakRate:                          0.3229,
		ImportOffPeakRate:                       0.1384,
		ExportStandardRate:                      0.0976,
		ExportPeakRate:                          0.2770,
		ExportOffPeakRate:                       0.0434,
		FluxImportStandardDollarsPerKWH:         0.255265,
		FluxImportPeakDollarsPerKWH:             0.356407,
		FluxImportOffPeakDollarsPerKWH:          0.154122,
		FluxExportStandardDollarsPerKWH:         0.105959,
		FluxExportPeakDollarsPerKWH:             0.288979,
		FluxExportOffPeakDollarsPerKWH:          0.044984,
		IntelliFluxStandardDollarsPerKWH:        0.231183,
		IntelliFluxPeakDollarsPerKWH:            0.288979,
		GoPeakRate:                              0.3303,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.362868,
		GoFixedDec2026PeakDollarsPerKWH:         0.364879,
		IOGPeakRate:                             0.2777,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.325278,
		IOGMaxPeakDollarsPerKWH:                 0.364417,
		IOGFixedPeakDollarsPerKWH:               0.381785,
		IOGFixedDec2026PeakDollarsPerKWH:        0.395651,
		IOGLegacyPeakDollarsPerKWH:              0.346640,
		CosyStandardRate:                        0.2745,
		CosyPeakRate:                            0.4118,
		CosyOffPeakRate:                         0.1346,
		CosyFixedStandardRate:                   0.3130,
		CosyFixedPeakRate:                       0.4694,
		CosyFixedOffPeakRate:                    0.1536,
		CosyFixedDec2026StandardDollarsPerKWH:   0.318566,
		CosyFixedDec2026PeakDollarsPerKWH:       0.477801,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.156247,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.318358,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.477538,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.156122,
	},
	"london": { // PES C / DNO 12
		RegionCode:                              "C",
		ImportStandardRate:                      0.2425,
		ImportPeakRate:                          0.3396,
		ImportOffPeakRate:                       0.1456,
		ExportStandardRate:                      0.0980,
		ExportPeakRate:                          0.2860,
		ExportOffPeakRate:                       0.0524,
		FluxImportStandardDollarsPerKWH:         0.267752,
		FluxImportPeakDollarsPerKWH:             0.373843,
		FluxImportOffPeakDollarsPerKWH:          0.161662,
		FluxExportStandardDollarsPerKWH:         0.111143,
		FluxExportPeakDollarsPerKWH:             0.303116,
		FluxExportOffPeakDollarsPerKWH:          0.047185,
		IntelliFluxStandardDollarsPerKWH:        0.242493,
		IntelliFluxPeakDollarsPerKWH:            0.303116,
		GoPeakRate:                              0.3453,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.383123,
		GoFixedDec2026PeakDollarsPerKWH:         0.386531,
		IOGPeakRate:                             0.2802,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.341553,
		IOGMaxPeakDollarsPerKWH:                 0.382729,
		IOGFixedPeakDollarsPerKWH:               0.404354,
		IOGFixedDec2026PeakDollarsPerKWH:        0.419488,
		IOGLegacyPeakDollarsPerKWH:              0.361200,
		CosyStandardRate:                        0.2880,
		CosyPeakRate:                            0.4319,
		CosyOffPeakRate:                         0.1412,
		CosyFixedStandardRate:                   0.3495,
		CosyFixedPeakRate:                       0.5242,
		CosyFixedOffPeakRate:                    0.1715,
		CosyFixedDec2026StandardDollarsPerKWH:   0.358108,
		CosyFixedDec2026PeakDollarsPerKWH:       0.537108,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.175641,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.333933,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.500899,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.163761,
	},
	"merseyside_wales": { // PES D / DNO 13
		RegionCode:                              "D",
		ImportStandardRate:                      0.2552,
		ImportPeakRate:                          0.3573,
		ImportOffPeakRate:                       0.1532,
		ExportStandardRate:                      0.1054,
		ExportPeakRate:                          0.3068,
		ExportOffPeakRate:                       0.0512,
		FluxImportStandardDollarsPerKWH:         0.280502,
		FluxImportPeakDollarsPerKWH:             0.391644,
		FluxImportOffPeakDollarsPerKWH:          0.169360,
		FluxExportStandardDollarsPerKWH:         0.116435,
		FluxExportPeakDollarsPerKWH:             0.317549,
		FluxExportOffPeakDollarsPerKWH:          0.049432,
		IntelliFluxStandardDollarsPerKWH:        0.254040,
		IntelliFluxPeakDollarsPerKWH:            0.317549,
		GoPeakRate:                              0.3575,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.403378,
		GoFixedDec2026PeakDollarsPerKWH:         0.405644,
		IOGPeakRate:                             0.3017,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.363146,
		IOGMaxPeakDollarsPerKWH:                 0.407225,
		IOGFixedPeakDollarsPerKWH:               0.427067,
		IOGFixedDec2026PeakDollarsPerKWH:        0.441291,
		IOGLegacyPeakDollarsPerKWH:              0.373086,
		CosyStandardRate:                        0.3017,
		CosyPeakRate:                            0.4525,
		CosyOffPeakRate:                         0.1479,
		CosyFixedStandardRate:                   0.3432,
		CosyFixedPeakRate:                       0.5149,
		CosyFixedOffPeakRate:                    0.1684,
		CosyFixedDec2026StandardDollarsPerKWH:   0.349754,
		CosyFixedDec2026PeakDollarsPerKWH:       0.524578,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.171543,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.349834,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.524751,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.171558,
	},
	"west_midlands": { // PES E / DNO 14
		RegionCode:                              "E",
		ImportStandardRate:                      0.2328,
		ImportPeakRate:                          0.3259,
		ImportOffPeakRate:                       0.1397,
		ExportStandardRate:                      0.0979,
		ExportPeakRate:                          0.2781,
		ExportOffPeakRate:                       0.0439,
		FluxImportStandardDollarsPerKWH:         0.257761,
		FluxImportPeakDollarsPerKWH:             0.359893,
		FluxImportOffPeakDollarsPerKWH:          0.155630,
		FluxExportStandardDollarsPerKWH:         0.106995,
		FluxExportPeakDollarsPerKWH:             0.291805,
		FluxExportOffPeakDollarsPerKWH:          0.045424,
		IntelliFluxStandardDollarsPerKWH:        0.233444,
		IntelliFluxPeakDollarsPerKWH:            0.291805,
		GoPeakRate:                              0.3333,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.367501,
		GoFixedDec2026PeakDollarsPerKWH:         0.369423,
		IOGPeakRate:                             0.2785,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.330171,
		IOGMaxPeakDollarsPerKWH:                 0.369753,
		IOGFixedPeakDollarsPerKWH:               0.386704,
		IOGFixedDec2026PeakDollarsPerKWH:        0.400447,
		IOGLegacyPeakDollarsPerKWH:              0.349561,
		CosyStandardRate:                        0.2772,
		CosyPeakRate:                            0.4158,
		CosyOffPeakRate:                         0.1359,
		CosyFixedStandardRate:                   0.3167,
		CosyFixedPeakRate:                       0.4751,
		CosyFixedOffPeakRate:                    0.1554,
		CosyFixedDec2026StandardDollarsPerKWH:   0.322743,
		CosyFixedDec2026PeakDollarsPerKWH:       0.484066,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.158295,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.321472,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.482209,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.157650,
	},
	"north_east": { // PES F / DNO 15
		RegionCode:                              "F",
		ImportStandardRate:                      0.2319,
		ImportPeakRate:                          0.3248,
		ImportOffPeakRate:                       0.1392,
		ExportStandardRate:                      0.0971,
		ExportPeakRate:                          0.2769,
		ExportOffPeakRate:                       0.0421,
		FluxImportStandardDollarsPerKWH:         0.256271,
		FluxImportPeakDollarsPerKWH:             0.357813,
		FluxImportOffPeakDollarsPerKWH:          0.154730,
		FluxExportStandardDollarsPerKWH:         0.106377,
		FluxExportPeakDollarsPerKWH:             0.290119,
		FluxExportOffPeakDollarsPerKWH:          0.045162,
		IntelliFluxStandardDollarsPerKWH:        0.232095,
		IntelliFluxPeakDollarsPerKWH:            0.290119,
		GoPeakRate:                              0.3332,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.366442,
		GoFixedDec2026PeakDollarsPerKWH:         0.368354,
		IOGPeakRate:                             0.2769,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.328789,
		IOGMaxPeakDollarsPerKWH:                 0.368540,
		IOGFixedPeakDollarsPerKWH:               0.386270,
		IOGFixedDec2026PeakDollarsPerKWH:        0.399720,
		IOGLegacyPeakDollarsPerKWH:              0.349472,
		CosyStandardRate:                        0.2756,
		CosyPeakRate:                            0.4134,
		CosyOffPeakRate:                         0.1352,
		CosyFixedStandardRate:                   0.3128,
		CosyFixedPeakRate:                       0.4692,
		CosyFixedOffPeakRate:                    0.1535,
		CosyFixedDec2026StandardDollarsPerKWH:   0.318705,
		CosyFixedDec2026PeakDollarsPerKWH:       0.478009,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.156315,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.319614,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.479421,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.156738,
	},
	"north_west": { // PES G / DNO 16
		RegionCode:                              "G",
		ImportStandardRate:                      0.2407,
		ImportPeakRate:                          0.3370,
		ImportOffPeakRate:                       0.1445,
		ExportStandardRate:                      0.1033,
		ExportPeakRate:                          0.2925,
		ExportOffPeakRate:                       0.0466,
		FluxImportStandardDollarsPerKWH:         0.266681,
		FluxImportPeakDollarsPerKWH:             0.372347,
		FluxImportOffPeakDollarsPerKWH:          0.161015,
		FluxExportStandardDollarsPerKWH:         0.110698,
		FluxExportPeakDollarsPerKWH:             0.301903,
		FluxExportOffPeakDollarsPerKWH:          0.046996,
		IntelliFluxStandardDollarsPerKWH:        0.241523,
		IntelliFluxPeakDollarsPerKWH:            0.301903,
		GoPeakRate:                              0.3425,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.384711,
		GoFixedDec2026PeakDollarsPerKWH:         0.388135,
		IOGPeakRate:                             0.2957,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.341340,
		IOGMaxPeakDollarsPerKWH:                 0.382607,
		IOGFixedPeakDollarsPerKWH:               0.406090,
		IOGFixedDec2026PeakDollarsPerKWH:        0.421087,
		IOGLegacyPeakDollarsPerKWH:              0.358518,
		CosyStandardRate:                        0.2868,
		CosyPeakRate:                            0.4302,
		CosyOffPeakRate:                         0.1407,
		CosyFixedStandardRate:                   0.3208,
		CosyFixedPeakRate:                       0.4812,
		CosyFixedOffPeakRate:                    0.1574,
		CosyFixedDec2026StandardDollarsPerKWH:   0.327059,
		CosyFixedDec2026PeakDollarsPerKWH:       0.490539,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.160412,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.332597,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.498895,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.163106,
	},
	"southern": { // PES H / DNO 20
		RegionCode:                              "H",
		ImportStandardRate:                      0.2434,
		ImportPeakRate:                          0.3408,
		ImportOffPeakRate:                       0.1461,
		ExportStandardRate:                      0.1008,
		ExportPeakRate:                          0.2900,
		ExportOffPeakRate:                       0.0474,
		FluxImportStandardDollarsPerKWH:         0.266452,
		FluxImportPeakDollarsPerKWH:             0.372027,
		FluxImportOffPeakDollarsPerKWH:          0.160877,
		FluxExportStandardDollarsPerKWH:         0.110603,
		FluxExportPeakDollarsPerKWH:             0.301643,
		FluxExportOffPeakDollarsPerKWH:          0.046956,
		IntelliFluxStandardDollarsPerKWH:        0.241315,
		IntelliFluxPeakDollarsPerKWH:            0.301643,
		GoPeakRate:                              0.3481,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.375445,
		GoFixedDec2026PeakDollarsPerKWH:         0.377443,
		IOGPeakRate:                             0.2879,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.336022,
		IOGMaxPeakDollarsPerKWH:                 0.376786,
		IOGFixedPeakDollarsPerKWH:               0.396252,
		IOGFixedDec2026PeakDollarsPerKWH:        0.409895,
		IOGLegacyPeakDollarsPerKWH:              0.363918,
		CosyStandardRate:                        0.2866,
		CosyPeakRate:                            0.4298,
		CosyOffPeakRate:                         0.1405,
		CosyFixedStandardRate:                   0.3208,
		CosyFixedPeakRate:                       0.4812,
		CosyFixedOffPeakRate:                    0.1574,
		CosyFixedDec2026StandardDollarsPerKWH:   0.327337,
		CosyFixedDec2026PeakDollarsPerKWH:       0.490956,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.160549,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.332310,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.498466,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.162965,
	},
	"south_east": { // PES J / DNO 19
		RegionCode:                              "J",
		ImportStandardRate:                      0.2458,
		ImportPeakRate:                          0.3441,
		ImportOffPeakRate:                       0.1475,
		ExportStandardRate:                      0.1024,
		ExportPeakRate:                          0.2979,
		ExportOffPeakRate:                       0.0505,
		FluxImportStandardDollarsPerKWH:         0.270612,
		FluxImportPeakDollarsPerKWH:             0.377835,
		FluxImportOffPeakDollarsPerKWH:          0.163388,
		FluxExportStandardDollarsPerKWH:         0.112329,
		FluxExportPeakDollarsPerKWH:             0.306353,
		FluxExportOffPeakDollarsPerKWH:          0.047689,
		IntelliFluxStandardDollarsPerKWH:        0.245082,
		IntelliFluxPeakDollarsPerKWH:            0.306353,
		GoPeakRate:                              0.3490,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.386300,
		GoFixedDec2026PeakDollarsPerKWH:         0.388937,
		IOGPeakRate:                             0.2937,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.347403,
		IOGMaxPeakDollarsPerKWH:                 0.389520,
		IOGFixedPeakDollarsPerKWH:               0.407537,
		IOGFixedDec2026PeakDollarsPerKWH:        0.421669,
		IOGLegacyPeakDollarsPerKWH:              0.364808,
		CosyStandardRate:                        0.2910,
		CosyPeakRate:                            0.4366,
		CosyOffPeakRate:                         0.1427,
		CosyFixedStandardRate:                   0.3111,
		CosyFixedPeakRate:                       0.4666,
		CosyFixedOffPeakRate:                    0.1527,
		CosyFixedDec2026StandardDollarsPerKWH:   0.317452,
		CosyFixedDec2026PeakDollarsPerKWH:       0.476130,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.155700,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.337498,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.506248,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.165510,
	},
	"south_wales": { // PES K / DNO 21
		RegionCode:                              "K",
		ImportStandardRate:                      0.2426,
		ImportPeakRate:                          0.3397,
		ImportOffPeakRate:                       0.1456,
		ExportStandardRate:                      0.1021,
		ExportPeakRate:                          0.2935,
		ExportOffPeakRate:                       0.0469,
		FluxImportStandardDollarsPerKWH:         0.267334,
		FluxImportPeakDollarsPerKWH:             0.373258,
		FluxImportOffPeakDollarsPerKWH:          0.161409,
		FluxExportStandardDollarsPerKWH:         0.110969,
		FluxExportPeakDollarsPerKWH:             0.302642,
		FluxExportOffPeakDollarsPerKWH:          0.047111,
		IntelliFluxStandardDollarsPerKWH:        0.242114,
		IntelliFluxPeakDollarsPerKWH:            0.302642,
		GoPeakRate:                              0.3451,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.382726,
		GoFixedDec2026PeakDollarsPerKWH:         0.385195,
		IOGPeakRate:                             0.2919,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.341234,
		IOGMaxPeakDollarsPerKWH:                 0.382729,
		IOGFixedPeakDollarsPerKWH:               0.403920,
		IOGFixedDec2026PeakDollarsPerKWH:        0.418035,
		IOGLegacyPeakDollarsPerKWH:              0.360965,
		CosyStandardRate:                        0.2875,
		CosyPeakRate:                            0.4313,
		CosyOffPeakRate:                         0.1410,
		CosyFixedStandardRate:                   0.3178,
		CosyFixedPeakRate:                       0.4767,
		CosyFixedOffPeakRate:                    0.1560,
		CosyFixedDec2026StandardDollarsPerKWH:   0.323717,
		CosyFixedDec2026PeakDollarsPerKWH:       0.485527,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.158773,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.333411,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.500116,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.163505,
	},
	"south_west": { // PES L / DNO 22
		RegionCode:                              "L",
		ImportStandardRate:                      0.2432,
		ImportPeakRate:                          0.3405,
		ImportOffPeakRate:                       0.1460,
		ExportStandardRate:                      0.1020,
		ExportPeakRate:                          0.2922,
		ExportOffPeakRate:                       0.0455,
		FluxImportStandardDollarsPerKWH:         0.267616,
		FluxImportPeakDollarsPerKWH:             0.373652,
		FluxImportOffPeakDollarsPerKWH:          0.161579,
		FluxExportStandardDollarsPerKWH:         0.111086,
		FluxExportPeakDollarsPerKWH:             0.302961,
		FluxExportOffPeakDollarsPerKWH:          0.047161,
		IntelliFluxStandardDollarsPerKWH:        0.242369,
		IntelliFluxPeakDollarsPerKWH:            0.302961,
		GoPeakRate:                              0.3470,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.382858,
		GoFixedDec2026PeakDollarsPerKWH:         0.385863,
		IOGPeakRate:                             0.2917,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.339957,
		IOGMaxPeakDollarsPerKWH:                 0.381273,
		IOGFixedPeakDollarsPerKWH:               0.404064,
		IOGFixedDec2026PeakDollarsPerKWH:        0.418326,
		IOGLegacyPeakDollarsPerKWH:              0.362828,
		CosyStandardRate:                        0.2878,
		CosyPeakRate:                            0.4317,
		CosyOffPeakRate:                         0.1411,
		CosyFixedStandardRate:                   0.3155,
		CosyFixedPeakRate:                       0.4733,
		CosyFixedOffPeakRate:                    0.1548,
		CosyFixedDec2026StandardDollarsPerKWH:   0.321490,
		CosyFixedDec2026PeakDollarsPerKWH:       0.482186,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.157681,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.333762,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.500643,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.163676,
	},
	"yorkshire": { // PES M / DNO 23
		RegionCode:                              "M",
		ImportStandardRate:                      0.2323,
		ImportPeakRate:                          0.3253,
		ImportOffPeakRate:                       0.1395,
		ExportStandardRate:                      0.0969,
		ExportPeakRate:                          0.2717,
		ExportOffPeakRate:                       0.0419,
		FluxImportStandardDollarsPerKWH:         0.257757,
		FluxImportPeakDollarsPerKWH:             0.359888,
		FluxImportOffPeakDollarsPerKWH:          0.155627,
		FluxExportStandardDollarsPerKWH:         0.106994,
		FluxExportPeakDollarsPerKWH:             0.291801,
		FluxExportOffPeakDollarsPerKWH:          0.045424,
		IntelliFluxStandardDollarsPerKWH:        0.233441,
		IntelliFluxPeakDollarsPerKWH:            0.291801,
		GoPeakRate:                              0.3306,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.369355,
		GoFixedDec2026PeakDollarsPerKWH:         0.371695,
		IOGPeakRate:                             0.2748,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.333362,
		IOGMaxPeakDollarsPerKWH:                 0.373270,
		IOGFixedPeakDollarsPerKWH:               0.389163,
		IOGFixedDec2026PeakDollarsPerKWH:        0.403645,
		IOGLegacyPeakDollarsPerKWH:              0.346899,
		CosyStandardRate:                        0.2772,
		CosyPeakRate:                            0.4158,
		CosyOffPeakRate:                         0.1359,
		CosyFixedStandardRate:                   0.3257,
		CosyFixedPeakRate:                       0.4885,
		CosyFixedOffPeakRate:                    0.1598,
		CosyFixedDec2026StandardDollarsPerKWH:   0.331793,
		CosyFixedDec2026PeakDollarsPerKWH:       0.497639,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.162734,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.321467,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.482201,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.157647,
	},
	"southern_scotland": { // PES N / DNO 18
		RegionCode:                              "N",
		ImportStandardRate:                      0.2377,
		ImportPeakRate:                          0.3328,
		ImportOffPeakRate:                       0.1427,
		ExportStandardRate:                      0.0955,
		ExportPeakRate:                          0.2719,
		ExportOffPeakRate:                       0.0442,
		FluxImportStandardDollarsPerKWH:         0.262823,
		FluxImportPeakDollarsPerKWH:             0.366961,
		FluxImportOffPeakDollarsPerKWH:          0.158686,
		FluxExportStandardDollarsPerKWH:         0.109097,
		FluxExportPeakDollarsPerKWH:             0.297536,
		FluxExportOffPeakDollarsPerKWH:          0.046316,
		IntelliFluxStandardDollarsPerKWH:        0.238029,
		IntelliFluxPeakDollarsPerKWH:            0.297536,
		GoPeakRate:                              0.3345,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.378092,
		GoFixedDec2026PeakDollarsPerKWH:         0.379447,
		IOGPeakRate:                             0.2722,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.342829,
		IOGMaxPeakDollarsPerKWH:                 0.384184,
		IOGFixedPeakDollarsPerKWH:               0.398567,
		IOGFixedDec2026PeakDollarsPerKWH:        0.412221,
		IOGLegacyPeakDollarsPerKWH:              0.350731,
		CosyStandardRate:                        0.2827,
		CosyPeakRate:                            0.4240,
		CosyOffPeakRate:                         0.1386,
		CosyFixedStandardRate:                   0.3201,
		CosyFixedPeakRate:                       0.4802,
		CosyFixedOffPeakRate:                    0.1571,
		CosyFixedDec2026StandardDollarsPerKWH:   0.325388,
		CosyFixedDec2026PeakDollarsPerKWH:       0.488033,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.159593,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.327785,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.491678,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.160746,
	},
	"northern_scotland": { // PES P / DNO 17
		RegionCode:                              "P",
		ImportStandardRate:                      0.2437,
		ImportPeakRate:                          0.3412,
		ImportOffPeakRate:                       0.1463,
		ExportStandardRate:                      0.0998,
		ExportPeakRate:                          0.2873,
		ExportOffPeakRate:                       0.0473,
		FluxImportStandardDollarsPerKWH:         0.265244,
		FluxImportPeakDollarsPerKWH:             0.370340,
		FluxImportOffPeakDollarsPerKWH:          0.160147,
		FluxExportStandardDollarsPerKWH:         0.110101,
		FluxExportPeakDollarsPerKWH:             0.300276,
		FluxExportOffPeakDollarsPerKWH:          0.046743,
		IntelliFluxStandardDollarsPerKWH:        0.240221,
		IntelliFluxPeakDollarsPerKWH:            0.300276,
		GoPeakRate:                              0.3445,
		GoOffPeakRate:                           0.0940,
		GoFixedPeakDollarsPerKWH:                0.379284,
		GoFixedDec2026PeakDollarsPerKWH:         0.382789,
		IOGPeakRate:                             0.2868,
		IOGOffPeakRate:                          0.0700,
		IOGFlexiblePeakDollarsPerKWH:            0.330278,
		IOGMaxPeakDollarsPerKWH:                 0.370723,
		IOGFixedPeakDollarsPerKWH:               0.401026,
		IOGFixedDec2026PeakDollarsPerKWH:        0.415709,
		IOGLegacyPeakDollarsPerKWH:              0.360434,
		CosyStandardRate:                        0.2853,
		CosyPeakRate:                            0.4279,
		CosyOffPeakRate:                         0.1399,
		CosyFixedStandardRate:                   0.3414,
		CosyFixedPeakRate:                       0.5120,
		CosyFixedOffPeakRate:                    0.1675,
		CosyFixedDec2026StandardDollarsPerKWH:   0.349754,
		CosyFixedDec2026PeakDollarsPerKWH:       0.524578,
		CosyFixedDec2026OffPeakDollarsPerKWH:    0.171543,
		CosyFixedDec2026V2StandardDollarsPerKWH: 0.330804,
		CosyFixedDec2026V2PeakDollarsPerKWH:     0.496206,
		CosyFixedDec2026V2OffPeakDollarsPerKWH:  0.162226,
	},
}

var octopusLocationChoices = []types.UtilityOptionChoice{
	{Value: "london", Name: "London (PES C / DNO 12)"},
	{Value: "eastern", Name: "Eastern England (PES A / DNO 10)"},
	{Value: "east_midlands", Name: "East Midlands (PES B / DNO 11)"},
	{Value: "merseyside_wales", Name: "Merseyside & North Wales (PES D / DNO 13)"},
	{Value: "west_midlands", Name: "West Midlands (PES E / DNO 14)"},
	{Value: "north_east", Name: "North East England (PES F / DNO 15)"},
	{Value: "north_west", Name: "North West England (PES G / DNO 16)"},
	{Value: "southern", Name: "Southern England (PES H / DNO 20)"},
	{Value: "south_east", Name: "South East England (PES J / DNO 19)"},
	{Value: "south_wales", Name: "South Wales (PES K / DNO 21)"},
	{Value: "south_west", Name: "South West England (PES L / DNO 22)"},
	{Value: "yorkshire", Name: "Yorkshire (PES M / DNO 23)"},
	{Value: "southern_scotland", Name: "Southern Scotland (PES N / DNO 18)"},
	{Value: "northern_scotland", Name: "Northern Scotland (PES P / DNO 17)"},
}

func normalizeOctopusLocation(location string) (string, octopusRateConfig, error) {
	loc := location
	if loc == "" {
		loc = "london"
	}
	cfg, ok := octopusRates[loc]
	if !ok {
		return "", octopusRateConfig{}, fmt.Errorf("unknown octopus location: %s", location)
	}
	return loc, cfg, nil
}

func appendOctopusFluxWindow(
	periods []types.UtilityFeesPeriod,
	start, end time.Time,
	importOffPeakDollarsPerKWH, exportOffPeakDollarsPerKWH float64,
	importPeakDollarsPerKWH, exportPeakDollarsPerKWH float64,
	importStandardDollarsPerKWH, exportStandardDollarsPerKWH float64,
) []types.UtilityFeesPeriod {
	standardHours := []types.UtilityHourPeriod{
		{HourStart: 5, HourEnd: 16},
		{HourStart: 19, HourEnd: 24},
		{HourStart: 0, HourEnd: 2},
	}

	// 1. Off-Peak: 02:00 – 05:00
	periods = append(periods,
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Off-Peak",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours:       []types.UtilityHourPeriod{{HourStart: 2, HourEnd: 5}},
			},
			DollarsPerKWH: importOffPeakDollarsPerKWH,
			Description:   "Octopus Flux Off-Peak Rate",
		},
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Off-Peak Export",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours:       []types.UtilityHourPeriod{{HourStart: 2, HourEnd: 5}},
			},
			DollarsPerKWH:            exportOffPeakDollarsPerKWH,
			SeparateGenerationCredit: true,
			Description:              "Octopus Flux Off-Peak Export Tariff",
		},
	)

	// 2. Peak: 16:00 – 19:00
	periods = append(periods,
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Peak",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours:       []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 19}},
			},
			DollarsPerKWH: importPeakDollarsPerKWH,
			Description:   "Octopus Flux Peak Rate",
		},
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Peak Export",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours:       []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 19}},
			},
			DollarsPerKWH:            exportPeakDollarsPerKWH,
			SeparateGenerationCredit: true,
			Description:              "Octopus Flux Peak Export Tariff",
		},
	)

	// 3. Standard / Day: 05:00 – 16:00 and 19:00 – 02:00
	periods = append(periods,
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Standard",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours:       standardHours,
			},
			DollarsPerKWH: importStandardDollarsPerKWH,
			Description:   "Octopus Flux Standard Rate",
		},
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Standard Export",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours:       standardHours,
			},
			DollarsPerKWH:            exportStandardDollarsPerKWH,
			SeparateGenerationCredit: true,
			Description:              "Octopus Flux Standard Export Tariff",
		},
	)

	return periods
}

func octopusFluxFees(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
	_, cfg, err := normalizeOctopusLocation(options.Location)
	if err != nil {
		return nil, err
	}

	fluxRevisionStart := time.Date(2026, time.October, 19, 0, 0, 0, 0, lonLocation)
	periods := make([]types.UtilityFeesPeriod, 0, 12)

	// Pre-2026-10-19 historical Octopus Flux rates.
	periods = appendOctopusFluxWindow(
		periods,
		time.Time{},
		fluxRevisionStart,
		cfg.ImportOffPeakRate,
		cfg.ExportOffPeakRate,
		cfg.ImportPeakRate,
		cfg.ExportPeakRate,
		cfg.ImportStandardRate,
		cfg.ExportStandardRate,
	)

	// Q4 2026 Octopus Flux rates effective 2026-10-19T00:00:00 Europe/London.
	periods = appendOctopusFluxWindow(
		periods,
		fluxRevisionStart,
		time.Time{},
		cfg.FluxImportOffPeakDollarsPerKWH,
		cfg.FluxExportOffPeakDollarsPerKWH,
		cfg.FluxImportPeakDollarsPerKWH,
		cfg.FluxExportPeakDollarsPerKWH,
		cfg.FluxImportStandardDollarsPerKWH,
		cfg.FluxExportStandardDollarsPerKWH,
	)

	return periods, nil
}

func octopusIntelligentFluxFees(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
	_, cfg, err := normalizeOctopusLocation(options.Location)
	if err != nil {
		return nil, err
	}

	// Split Standard hours at midnight (00:00-16:00 and 19:00-24:00) so TimePeriod.Contains keeps hStart < hEnd.
	standardHours := []types.UtilityHourPeriod{
		{HourStart: 0, HourEnd: 16},
		{HourStart: 19, HourEnd: 24},
	}
	peakHours := []types.UtilityHourPeriod{
		{HourStart: 16, HourEnd: 19},
	}

	periods := []types.UtilityFeesPeriod{
		// 1. Peak: 16:00 – 19:00 (1:1 import & export parity)
		{
			TimePeriod: types.TimePeriod{
				Name:        "Peak",
				LocationPtr: lonLocation,
				Hours:       peakHours,
			},
			DollarsPerKWH: cfg.IntelliFluxPeakDollarsPerKWH,
			Description:   "Intelligent Octopus Flux Peak Rate",
		},
		{
			TimePeriod: types.TimePeriod{
				Name:        "Peak Export",
				LocationPtr: lonLocation,
				Hours:       peakHours,
			},
			DollarsPerKWH:            cfg.IntelliFluxPeakDollarsPerKWH,
			SeparateGenerationCredit: true,
			Description:              "Intelligent Octopus Flux Peak Export Tariff",
		},
		// 2. Standard / Day: 00:00 – 16:00 and 19:00 – 24:00 (1:1 import & export parity)
		{
			TimePeriod: types.TimePeriod{
				Name:        "Standard",
				LocationPtr: lonLocation,
				Hours:       standardHours,
			},
			DollarsPerKWH: cfg.IntelliFluxStandardDollarsPerKWH,
			Description:   "Intelligent Octopus Flux Standard Rate",
		},
		{
			TimePeriod: types.TimePeriod{
				Name:        "Standard Export",
				LocationPtr: lonLocation,
				Hours:       standardHours,
			},
			DollarsPerKWH:            cfg.IntelliFluxStandardDollarsPerKWH,
			SeparateGenerationCredit: true,
			Description:              "Intelligent Octopus Flux Standard Export Tariff",
		},
	}

	return periods, nil
}

func octopusExportPeriods(options types.UtilityRateOptions) []types.UtilityFeesPeriod {
	exportDollarsPerKWH := octopusOutgoing12pDollarsPerKWH // Default: Outgoing Octopus 12p/kWh (OUTGOING-VAR-24-10-26)
	switch options.GenerationRate {
	case "outgoing_15p":
		exportDollarsPerKWH = octopusOutgoing15pDollarsPerKWH
	case "outgoing_12p":
		exportDollarsPerKWH = octopusOutgoing12pDollarsPerKWH
	case "outgoing_prime", "outgoing_agile", "none":
		exportDollarsPerKWH = 0.0
	}

	if options.GenerationRate == "outgoing_prime" {
		// Prime Outgoing Octopus: 16p/kWh Peak pre-2026-12-19, 18p/kWh Peak eff. 2026-12-19 (16:00 – 19:00),
		// 9p/kWh Off-Peak (all other hours).
		primeDec2026Start := time.Date(2026, time.December, 19, 0, 0, 0, 0, lonLocation)
		peakHours := []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 19}}
		return []types.UtilityFeesPeriod{
			{
				TimePeriod: types.TimePeriod{
					Name:        "Prime Export",
					End:         primeDec2026Start,
					LocationPtr: lonLocation,
					Hours:       peakHours,
				},
				DollarsPerKWH:            octopusPrimeExportPeakDollarsPerKWH,
				SeparateGenerationCredit: true,
				Description:              "Prime Outgoing Octopus Peak Export Tariff",
			},
			{
				TimePeriod: types.TimePeriod{
					Name:        "Prime Export",
					Start:       primeDec2026Start,
					LocationPtr: lonLocation,
					Hours:       peakHours,
				},
				DollarsPerKWH:            octopusPrimeExportDec2026PeakDollarsPerKWH,
				SeparateGenerationCredit: true,
				Description:              "Prime Outgoing Octopus Peak Export Tariff",
			},
			{
				TimePeriod: types.TimePeriod{
					Name:        "Off-Peak Export",
					LocationPtr: lonLocation,
					Hours: []types.UtilityHourPeriod{
						{HourStart: 0, HourEnd: 16},
						{HourStart: 19, HourEnd: 24},
					},
				},
				DollarsPerKWH:            octopusPrimeExportOffPeakDollarsPerKWH,
				SeparateGenerationCredit: true,
				Description:              "Prime Outgoing Octopus Off-Peak Export Tariff",
			},
		}
	}
	if exportDollarsPerKWH > 0 {
		return []types.UtilityFeesPeriod{
			{
				TimePeriod: types.TimePeriod{
					LocationPtr: lonLocation,
				},
				DollarsPerKWH:            exportDollarsPerKWH,
				SeparateGenerationCredit: true,
				Description:              "Outgoing Octopus Export Tariff",
			},
		}
	}
	return nil
}

func appendOctopusGoWindow(
	periods []types.UtilityFeesPeriod,
	start, end time.Time,
	offPeakDollarsPerKWH, peakDollarsPerKWH float64,
) []types.UtilityFeesPeriod {
	return append(periods,
		// 1. Overnight Off-Peak: 00:30 – 05:30 (5 hours)
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Off-Peak",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours: []types.UtilityHourPeriod{
					{HourStart: 0, MinuteStart: 30, HourEnd: 5, MinuteEnd: 30},
				},
			},
			DollarsPerKWH: offPeakDollarsPerKWH,
			Description:   "Octopus Go Off-Peak Rate",
		},
		// 2. Day Peak: 05:30 – 00:30 (19 hours)
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Peak",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours: []types.UtilityHourPeriod{
					{HourStart: 0, HourEnd: 0, MinuteEnd: 30},
					{HourStart: 5, MinuteStart: 30, HourEnd: 24},
				},
			},
			DollarsPerKWH: peakDollarsPerKWH,
			Description:   "Octopus Go Day Rate",
		},
	)
}

func octopusGoFees(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
	_, cfg, err := normalizeOctopusLocation(options.Location)
	if err != nil {
		return nil, err
	}

	var periods []types.UtilityFeesPeriod
	if options.RateClass == "fixed" {
		fixedDec2026Start := time.Date(2026, time.December, 12, 0, 0, 0, 0, lonLocation)
		periods = make([]types.UtilityFeesPeriod, 0, 6)
		periods = appendOctopusGoWindow(
			periods,
			time.Time{},
			fixedDec2026Start,
			octopusGoFixedOffPeakDollarsPerKWH,
			cfg.GoFixedPeakDollarsPerKWH,
		)
		periods = appendOctopusGoWindow(
			periods,
			fixedDec2026Start,
			time.Time{},
			octopusGoFixedDec2026OffPeakDollarsPerKWH,
			cfg.GoFixedDec2026PeakDollarsPerKWH,
		)
	} else {
		periods = appendOctopusGoWindow(
			periods,
			time.Time{},
			time.Time{},
			cfg.GoOffPeakRate,
			cfg.GoPeakRate,
		)
	}

	periods = append(periods, octopusExportPeriods(options)...)
	return periods, nil
}

func appendOctopusIntelligentGoWindow(
	periods []types.UtilityFeesPeriod,
	start, end time.Time,
	offPeakDollarsPerKWH, peakDollarsPerKWH float64,
) []types.UtilityFeesPeriod {
	return append(periods,
		// 1. Overnight Off-Peak: 23:30 – 05:30 (6 hours)
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Off-Peak",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours: []types.UtilityHourPeriod{
					{HourStart: 23, MinuteStart: 30, HourEnd: 24},
					{HourStart: 0, HourEnd: 5, MinuteEnd: 30},
				},
			},
			DollarsPerKWH: offPeakDollarsPerKWH,
			Description:   "Intelligent Octopus Go Off-Peak Rate",
		},
		// 2. Day Peak: 05:30 – 23:30 (18 hours)
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Peak",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours: []types.UtilityHourPeriod{
					{HourStart: 5, MinuteStart: 30, HourEnd: 23, MinuteEnd: 30},
				},
			},
			DollarsPerKWH: peakDollarsPerKWH,
			Description:   "Intelligent Octopus Go Day Rate",
		},
	)
}

func octopusIntelligentGoFees(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
	_, cfg, err := normalizeOctopusLocation(options.Location)
	if err != nil {
		return nil, err
	}

	var periods []types.UtilityFeesPeriod
	switch options.RateClass {
	case "max":
		periods = appendOctopusIntelligentGoWindow(
			periods,
			time.Time{},
			time.Time{},
			octopusIOGMaxOffPeakDollarsPerKWH,
			cfg.IOGMaxPeakDollarsPerKWH,
		)
	case "fixed":
		fixedDec2026Start := time.Date(2026, time.December, 12, 0, 0, 0, 0, lonLocation)
		periods = make([]types.UtilityFeesPeriod, 0, 6)
		periods = appendOctopusIntelligentGoWindow(
			periods,
			time.Time{},
			fixedDec2026Start,
			octopusIOGFixedOffPeakDollarsPerKWH,
			cfg.IOGFixedPeakDollarsPerKWH,
		)
		periods = appendOctopusIntelligentGoWindow(
			periods,
			fixedDec2026Start,
			time.Time{},
			octopusIOGFixedDec2026OffPeakDollarsPerKWH,
			cfg.IOGFixedDec2026PeakDollarsPerKWH,
		)
	case "legacy_24_10_29":
		periods = appendOctopusIntelligentGoWindow(
			periods,
			time.Time{},
			time.Time{},
			octopusIOGLegacyOffPeakDollarsPerKWH,
			cfg.IOGLegacyPeakDollarsPerKWH,
		)
	default:
		// Default flexible (including empty or unrecognized/stale RateClass fallback):
		// preserve pre-2026-11-04 INTELLI-VAR-22-10-14 historical rates and transition
		// to IOG-SMB-VAR-26-11-04 at 2026-11-04T00:00:00 Europe/London.
		iogRevisionStart := time.Date(2026, time.November, 4, 0, 0, 0, 0, lonLocation)
		periods = make([]types.UtilityFeesPeriod, 0, 6)
		periods = appendOctopusIntelligentGoWindow(
			periods,
			time.Time{},
			iogRevisionStart,
			cfg.IOGOffPeakRate,
			cfg.IOGPeakRate,
		)
		periods = appendOctopusIntelligentGoWindow(
			periods,
			iogRevisionStart,
			time.Time{},
			octopusIOGFlexibleOffPeakDollarsPerKWH,
			cfg.IOGFlexiblePeakDollarsPerKWH,
		)
	}

	periods = append(periods, octopusExportPeriods(options)...)
	return periods, nil
}

func appendOctopusCosyWindow(
	periods []types.UtilityFeesPeriod,
	start, end time.Time,
	offPeakDollarsPerKWH, peakDollarsPerKWH, standardDollarsPerKWH float64,
) []types.UtilityFeesPeriod {
	return append(periods,
		// 1. Off-Peak ("Cosy" hours): 04:00 – 07:00, 13:00 – 16:00, and 22:00 – 00:00 (8 hours)
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Off-Peak",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours: []types.UtilityHourPeriod{
					{HourStart: 4, HourEnd: 7},
					{HourStart: 13, HourEnd: 16},
					{HourStart: 22, HourEnd: 24},
				},
			},
			DollarsPerKWH: offPeakDollarsPerKWH,
			Description:   "Cosy Octopus Off-Peak Rate",
		},
		// 2. Peak: 16:00 – 19:00 (3 hours)
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Peak",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours: []types.UtilityHourPeriod{
					{HourStart: 16, HourEnd: 19},
				},
			},
			DollarsPerKWH: peakDollarsPerKWH,
			Description:   "Cosy Octopus Peak Rate",
		},
		// 3. Standard / Day: 00:00 – 04:00, 07:00 – 13:00, and 19:00 – 22:00 (13 hours)
		types.UtilityFeesPeriod{
			TimePeriod: types.TimePeriod{
				Name:        "Standard",
				Start:       start,
				End:         end,
				LocationPtr: lonLocation,
				Hours: []types.UtilityHourPeriod{
					{HourStart: 0, HourEnd: 4},
					{HourStart: 7, HourEnd: 13},
					{HourStart: 19, HourEnd: 22},
				},
			},
			DollarsPerKWH: standardDollarsPerKWH,
			Description:   "Cosy Octopus Standard Rate",
		},
	)
}

func octopusCosyFees(options types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
	_, cfg, err := normalizeOctopusLocation(options.Location)
	if err != nil {
		return nil, err
	}

	var periods []types.UtilityFeesPeriod
	if options.RateClass == "fixed" {
		fixedDec2026Start := time.Date(2026, time.December, 12, 0, 0, 0, 0, lonLocation)
		fixedDec23Start := time.Date(2026, time.December, 23, 0, 0, 0, 0, lonLocation)
		periods = make([]types.UtilityFeesPeriod, 0, 12)
		periods = appendOctopusCosyWindow(
			periods,
			time.Time{},
			fixedDec2026Start,
			cfg.CosyFixedOffPeakRate,
			cfg.CosyFixedPeakRate,
			cfg.CosyFixedStandardRate,
		)
		periods = appendOctopusCosyWindow(
			periods,
			fixedDec2026Start,
			fixedDec23Start,
			cfg.CosyFixedDec2026OffPeakDollarsPerKWH,
			cfg.CosyFixedDec2026PeakDollarsPerKWH,
			cfg.CosyFixedDec2026StandardDollarsPerKWH,
		)
		periods = appendOctopusCosyWindow(
			periods,
			fixedDec23Start,
			time.Time{},
			cfg.CosyFixedDec2026V2OffPeakDollarsPerKWH,
			cfg.CosyFixedDec2026V2PeakDollarsPerKWH,
			cfg.CosyFixedDec2026V2StandardDollarsPerKWH,
		)
	} else {
		periods = appendOctopusCosyWindow(
			periods,
			time.Time{},
			time.Time{},
			cfg.CosyOffPeakRate,
			cfg.CosyPeakRate,
			cfg.CosyStandardRate,
		)
	}

	periods = append(periods, octopusExportPeriods(options)...)
	return periods, nil
}

func octopusLocationOption() types.UtilityRateOption {
	return types.UtilityRateOption{
		Field:       "location",
		Name:        "Distribution Network (DNO / PES Region)",
		Type:        types.UtilityOptionTypeSelect,
		Description: "Select your regional electricity distribution network area.",
		Choices:     octopusLocationChoices,
		Default:     "london",
	}
}

func octopusGenerationRateOption() types.UtilityRateOption {
	return types.UtilityRateOption{
		Field:       "generationRate",
		Name:        "Export Tariff",
		Type:        types.UtilityOptionTypeSelect,
		Description: "Select your export credit agreement (e.g. Outgoing Octopus).",
		Choices: []types.UtilityOptionChoice{
			{Value: "outgoing_12p", Name: "Outgoing Octopus (12p/kWh)"},
			{Value: "outgoing_15p", Name: "Outgoing Octopus Fixed (15p/kWh)"},
			{Value: "outgoing_prime", Name: "Prime Outgoing Octopus (18p Peak / 9p Off-Peak)"},
			{Value: "outgoing_agile", Name: "Agile Outgoing Octopus"},
			{Value: "none", Name: "No Export Credit"},
		},
		Default: "outgoing_12p",
	}
}

func octopusGoRateOptions() []types.UtilityRateOption {
	return []types.UtilityRateOption{
		{
			Field:       "rateClass",
			Name:        "Tariff Type",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select whether you are on the variable Flexible tariff or the 12M Fixed tariff.",
			Choices: []types.UtilityOptionChoice{
				{Value: "flexible", Name: "Octopus Go (Flexible)"},
				{Value: "fixed", Name: "Octopus Go 12M Fixed"},
			},
			Default: "flexible",
		},
		octopusLocationOption(),
		octopusGenerationRateOption(),
	}
}

func octopusIntelligentGoRateOptions() []types.UtilityRateOption {
	return []types.UtilityRateOption{
		{
			Field:       "rateClass",
			Name:        "Tariff Type",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select your Intelligent Octopus Go tariff variant.",
			Choices: []types.UtilityOptionChoice{
				{Value: "flexible", Name: "Intelligent Octopus Go (Flexible)"},
				{Value: "max", Name: "Intelligent Octopus Go Max"},
				{Value: "fixed", Name: "Intelligent Octopus Go 12M Fixed"},
				{Value: "legacy_24_10_29", Name: "Intelligent Octopus Go (Legacy Oct 2024)"},
			},
			Default: "flexible",
		},
		octopusLocationOption(),
		octopusGenerationRateOption(),
	}
}

func octopusCosyRateOptions() []types.UtilityRateOption {
	return []types.UtilityRateOption{
		{
			Field:       "rateClass",
			Name:        "Tariff Type",
			Type:        types.UtilityOptionTypeSelect,
			Description: "Select whether you are on the variable Flexible tariff or the 12M Fixed tariff.",
			Choices: []types.UtilityOptionChoice{
				{Value: "flexible", Name: "Cosy Octopus (Flexible)"},
				{Value: "fixed", Name: "Cosy Octopus 12M Fixed"},
			},
			Default: "flexible",
		},
		octopusLocationOption(),
		octopusGenerationRateOption(),
	}
}

// octopusUtilityInfo returns metadata for Octopus Energy (UK).
func octopusUtilityInfo() types.UtilityProviderInfo {
	return types.UtilityProviderInfo{
		ID:   "octopus",
		Name: "Octopus Energy (UK)",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "octopus_flux",
				Name:    "Octopus Flux",
				Options: []types.UtilityRateOption{octopusLocationOption()},
				GetFees: octopusFluxFees,
			},
			{
				ID:      "octopus_intelligent_flux",
				Name:    "Intelligent Octopus Flux",
				Options: []types.UtilityRateOption{octopusLocationOption()},
				GetFees: octopusIntelligentFluxFees,
			},
			{
				ID:      "octopus_go",
				Name:    "Octopus Go",
				Options: octopusGoRateOptions(),
				GetFees: octopusGoFees,
			},
			{
				ID:      "octopus_intelligent_go",
				Name:    "Intelligent Octopus Go",
				Options: octopusIntelligentGoRateOptions(),
				GetFees: octopusIntelligentGoFees,
			},
			{
				ID:      "octopus_cosy",
				Name:    "Cosy Octopus",
				Options: octopusCosyRateOptions(),
				GetFees: octopusCosyFees,
			},
		},
	}
}

// baseOctopus implements the dynamic export pricing provider for Octopus Energy UK
// (specifically Agile Outgoing Octopus, product AGILE-OUTGOING-19-05-13).
type baseOctopus struct {
	apiURL  string
	client  *http.Client
	db      storage.Database
	nowFunc func() time.Time
	cache   *priceStateCache
}

func newBaseOctopus(db storage.Database) *baseOctopus {
	c := &baseOctopus{
		apiURL: defaultOctopusAPIURL,
		client: common.SSRFSafeHTTPClient(10 * time.Second),
		db:     db,
	}
	c.cache = newPriceStateCache(
		db,
		func(loc string) string { return "octopus_" + loc },
		lonLocation,
		30*time.Minute,
		c.now,
	)
	return c
}

func configuredOctopus(db storage.Database) *baseOctopus {
	c := newBaseOctopus(db)
	apiURL := lflag.String("octopus-api-url", defaultOctopusAPIURL, "URL for the Octopus Energy API")
	lflag.Do(func() {
		c.apiURL = *apiURL
	})
	return c
}

func (c *baseOctopus) now() time.Time {
	if c.nowFunc != nil {
		return c.nowFunc()
	}
	return time.Now()
}

// Region returns a UtilityPrices provider bound to a specific UK DNO / PES region.
func (c *baseOctopus) Region(location string) (*baseOctopusRegion, error) {
	loc, _, err := normalizeOctopusLocation(location)
	if err != nil {
		return nil, err
	}
	return &baseOctopusRegion{
		base:     c,
		location: loc,
	}, nil
}

// baseOctopusRegion binds baseOctopus to a specific UK distribution network region and implements UtilityPrices.
type baseOctopusRegion struct {
	base     *baseOctopus
	location string
}

func octopusSupportsGenerationRate(rateID string) bool {
	switch rateID {
	case "octopus_flux", "octopus_intelligent_flux":
		return false
	default:
		return true
	}
}

func (r *baseOctopusRegion) settingsMatch(settings types.Settings) bool {
	if !octopusSupportsGenerationRate(settings.UtilityRate) {
		return false
	}
	loc, _, err := normalizeOctopusLocation(settings.UtilityRateOptions.Location)
	if err != nil {
		return false
	}
	return settings.UtilityRateOptions.GenerationRate == "outgoing_agile" && r.location == loc
}

func (r *baseOctopusRegion) GetCurrentPrice(ctx context.Context) (types.Price, error) {
	return r.base.GetCurrentPrice(ctx, r.location)
}

func (r *baseOctopusRegion) GetFuturePrices(ctx context.Context) ([]types.Price, error) {
	return r.base.GetFuturePrices(ctx, r.location)
}

func (r *baseOctopusRegion) GetConfirmedPrices(ctx context.Context, start, end time.Time) ([]types.Price, error) {
	return r.base.GetConfirmedPrices(ctx, r.location, start, end)
}

type octopusUnitRateEntry struct {
	ValueExcVAT float64   `json:"value_exc_vat"`
	ValueIncVAT float64   `json:"value_inc_vat"`
	ValidFrom   time.Time `json:"valid_from"`
	ValidTo     time.Time `json:"valid_to"`
}

type octopusUnitRatesResponse struct {
	Count    int                    `json:"count"`
	Next     *string                `json:"next"`
	Previous *string                `json:"previous"`
	Results  []octopusUnitRateEntry `json:"results"`
}

func normalizeOriginHost(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (strings.EqualFold(u.Scheme, "https") && port == "443") ||
		(strings.EqualFold(u.Scheme, "http") && port == "80") {
		port = ""
	}
	if port != "" {
		return net.JoinHostPort(host, port)
	}
	if strings.Contains(host, ":") {
		return "[" + host + "]"
	}
	return host
}

func validateOctopusNextURL(rawNext string, baseURL *url.URL, expectedPathPrefix string) error {
	nextURL, err := url.Parse(rawNext)
	if err != nil {
		return fmt.Errorf("invalid octopus pagination url: %w", err)
	}
	if nextURL.Scheme == "" || nextURL.Hostname() == "" || nextURL.User != nil {
		return fmt.Errorf("invalid octopus pagination url: unexpected origin in %q", nextURL.Redacted())
	}
	if !strings.EqualFold(nextURL.Scheme, baseURL.Scheme) {
		return fmt.Errorf("invalid octopus pagination url: scheme %q does not match %q", nextURL.Scheme, baseURL.Scheme)
	}
	if normalizeOriginHost(nextURL) != normalizeOriginHost(baseURL) {
		return fmt.Errorf("invalid octopus pagination url: host %q does not match %q", nextURL.Host, baseURL.Host)
	}
	cleanedPath := path.Clean(nextURL.Path)
	if cleanedPath != expectedPathPrefix && !strings.HasPrefix(cleanedPath, expectedPathPrefix+"/") {
		return fmt.Errorf("invalid octopus pagination url: path %q outside expected prefix %q", nextURL.Path, expectedPathPrefix)
	}
	return nil
}

// fetchOctopusRates queries the Octopus Energy standard-unit-rates endpoint for Agile Outgoing,
// caches the results in memory, and upserts changed slots to the database.
func (c *baseOctopus) fetchOctopusRates(ctx context.Context, loc string, start, end time.Time) ([]types.Price, error) {
	loc, cfg, err := normalizeOctopusLocation(loc)
	if err != nil {
		return nil, err
	}

	baseURL := strings.TrimRight(c.apiURL, "/")
	if baseURL == "" {
		baseURL = defaultOctopusAPIURL
	}
	parsedBaseURL, err := url.Parse(baseURL)
	if err != nil || parsedBaseURL.Scheme == "" || parsedBaseURL.Hostname() == "" {
		return nil, fmt.Errorf("invalid octopus api base url %q", baseURL)
	}
	tariffCode := fmt.Sprintf("E-1R-%s-%s", octopusAgileOutgoingProduct, cfg.RegionCode)
	expectedPathPrefix := fmt.Sprintf("%s/products/%s/electricity-tariffs/%s/standard-unit-rates",
		strings.TrimRight(parsedBaseURL.Path, "/"),
		url.PathEscape(octopusAgileOutgoingProduct),
		url.PathEscape(tariffCode),
	)
	endpoint := fmt.Sprintf("%s/products/%s/electricity-tariffs/%s/standard-unit-rates/?period_from=%s&period_to=%s&page_size=1500",
		baseURL,
		url.PathEscape(octopusAgileOutgoingProduct),
		url.PathEscape(tariffCode),
		url.QueryEscape(start.UTC().Format(time.RFC3339)),
		url.QueryEscape(end.UTC().Format(time.RFC3339)),
	)

	var allPrices []types.Price
	const maxPages = 10
	for page := 0; page < maxPages && endpoint != ""; page++ {
		req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")

		resp, err := c.client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("failed to request octopus unit rates: %w", err)
		}
		bodyBytes, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, fmt.Errorf("failed to read octopus unit rates response: %w", readErr)
		}

		if resp.StatusCode != http.StatusOK {
			errBody := bodyBytes
			if len(errBody) > maxOctopusErrorBodyBytes {
				errBody = errBody[:maxOctopusErrorBodyBytes]
			}
			return nil, fmt.Errorf("octopus api error status %d: %s", resp.StatusCode, string(errBody))
		}

		var parsed octopusUnitRatesResponse
		if err := json.Unmarshal(bodyBytes, &parsed); err != nil {
			return nil, fmt.Errorf("failed to parse octopus unit rates response: %w", err)
		}

		for _, entry := range parsed.Results {
			if entry.ValidFrom.IsZero() || entry.ValidTo.IsZero() {
				continue
			}
			// Octopus returns unit rates in pence/kWh (p/kWh); divide by 100 to convert to £/kWh.
			creditGBPPerKWH := entry.ValueIncVAT / 100.0
			allPrices = append(allPrices, types.Price{
				Provider:                      "octopus",
				TSStart:                       entry.ValidFrom.In(lonLocation),
				TSEnd:                         entry.ValidTo.In(lonLocation),
				DollarsPerKWH:                 0,
				GenerationCreditDollarsPerKWH: creditGBPPerKWH,
				SeparateGenerationCredit:      true,
			})
		}

		if parsed.Next != nil && *parsed.Next != "" {
			if err := validateOctopusNextURL(*parsed.Next, parsedBaseURL, expectedPathPrefix); err != nil {
				return nil, err
			}
			endpoint = *parsed.Next
		} else {
			endpoint = ""
		}
	}

	if len(allPrices) == 0 {
		return nil, fmt.Errorf("no octopus unit rates returned for %s between %s and %s",
			loc, start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339))
	}

	slices.SortFunc(allPrices, func(a, b types.Price) int {
		return a.TSStart.Compare(b.TSStart)
	})

	cache := c.cache
	states := pricesToStates(allPrices, true, c.now())
	if err := cache.Persist(ctx, loc, states); err != nil {
		log.Ctx(ctx).WarnContext(ctx, "failed to upsert octopus prices to database",
			slog.String("utilityID", "octopus_"+loc),
			slog.Any("error", err),
		)
	}

	return allPrices, nil
}

// GetCurrentPrice returns the half-hourly Agile Outgoing rate for the current 30-minute settlement period.
// If next-day publication is delayed past 23:00 UK time, it serves the latest published slot's export rate
// aligned to the current 30-minute window without persisting fabricated slots.
func (c *baseOctopus) GetCurrentPrice(ctx context.Context, location string) (types.Price, error) {
	loc, _, err := normalizeOctopusLocation(location)
	if err != nil {
		return types.Price{}, err
	}
	nowLon := c.now().In(lonLocation)
	slotStart := nowLon.Truncate(30 * time.Minute)
	slotEnd := slotStart.Add(30 * time.Minute)
	prices, err := c.getPrices(ctx, loc, slotStart, slotEnd)
	if err != nil {
		return types.Price{}, fmt.Errorf("failed to get current octopus price for %s: %w", location, err)
	}
	if len(prices) > 0 {
		return prices[0], nil
	}

	today := truncateDay(nowLon)
	todayPublishEnd := time.Date(today.Year(), today.Month(), today.Day(), 23, 0, 0, 0, lonLocation)
	if !slotStart.Before(todayPublishEnd) {
		if latest, ok := c.cache.LatestSlotBefore(loc, today, slotStart); ok {
			p := latest.Price
			p.TSStart = slotStart
			p.TSEnd = slotEnd
			return p, nil
		}
	}

	return types.Price{}, fmt.Errorf("no current octopus price found for %s at %s", location, nowLon.Format(time.RFC3339))
}

// GetFuturePrices returns the published half-hourly Agile Outgoing rates from now onward.
//
// Octopus Agile Publication Timeline:
// Octopus publishes next-day half-hourly rates (covering 23:00 UK local time today through 23:00 UK local time tomorrow)
// around 16:00 UK local time each day.
//   - Prior to 16:00 UK time: Published rates are available up to 23:00 today.
//   - At or after 16:00 UK time: Published rates are available up to 23:00 tomorrow.
//
// GetFuturePrices returns only the actual published rates from Octopus without fabricating or predicting
// missing future intervals (Server.getFuturePrices estimates any un-published hours from historical data).
func (c *baseOctopus) GetFuturePrices(ctx context.Context, location string) ([]types.Price, error) {
	loc, _, err := normalizeOctopusLocation(location)
	if err != nil {
		return nil, err
	}
	nowLon := c.now().In(lonLocation)
	today := truncateDay(nowLon)
	todayPublishEnd := time.Date(today.Year(), today.Month(), today.Day(), 23, 0, 0, 0, lonLocation)
	firstFutureSlot := nowLon.Truncate(30 * time.Minute).Add(30 * time.Minute)
	tomorrowEnd := today.AddDate(0, 0, 2)
	prices, err := c.getPrices(ctx, loc, firstFutureSlot, tomorrowEnd)
	if err != nil {
		return nil, fmt.Errorf("failed to get future octopus prices for %s: %w", location, err)
	}
	if len(prices) == 0 {
		if !firstFutureSlot.Before(todayPublishEnd) {
			if _, ok := c.cache.LatestSlotBefore(loc, today, firstFutureSlot); ok {
				return []types.Price{}, nil
			}
		}
		return nil, fmt.Errorf("no future octopus prices found for %s", location)
	}
	return prices, nil
}

// GetConfirmedPrices returns confirmed half-hourly Agile Outgoing rates for the specified time range,
// checking in-memory cache and Firestore before querying the Octopus Energy API.
func (c *baseOctopus) GetConfirmedPrices(ctx context.Context, location string, start, end time.Time) ([]types.Price, error) {
	return c.getPrices(ctx, location, start, end)
}

// getPrices retrieves half-hourly Agile Outgoing rates for [start, end), checking in-memory cache
// and Firestore before querying the Octopus Energy API. Because Agile Outgoing rates are day-ahead
// settled and final as soon as published, GetCurrentPrice, GetFuturePrices, and GetConfirmedPrices
// all share this unified lookup path.
func (c *baseOctopus) getPrices(ctx context.Context, location string, start, end time.Time) ([]types.Price, error) {
	loc, _, err := normalizeOctopusLocation(location)
	if err != nil {
		return nil, err
	}
	if !start.Before(end) {
		return nil, nil
	}

	now := c.now()
	nowLon := now.In(lonLocation)
	today := truncateDay(nowLon)
	todayPublishEnd := time.Date(today.Year(), today.Month(), today.Day(), 23, 0, 0, 0, lonLocation)
	tomorrow := today.AddDate(0, 0, 1)
	tomorrowPublishEnd := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 23, 0, 0, 0, lonLocation)
	tomorrowEnd := today.AddDate(0, 0, 2)

	expectedEnd := todayPublishEnd
	if nowLon.Hour() >= 16 {
		expectedEnd = tomorrowPublishEnd
	}

	startLon := start.In(lonLocation).Truncate(30 * time.Minute)
	endLon := end.In(lonLocation)
	if endLon.Truncate(30 * time.Minute).Before(endLon) {
		endLon = endLon.Truncate(30 * time.Minute).Add(30 * time.Minute)
	}

	checkEnd := endLon
	if checkEnd.After(expectedEnd) {
		checkEnd = expectedEnd
	}

	// If the requested range starts at or after the latest published horizon (expectedEnd),
	// return any cached slots without querying the DB or API for unpublished future dates.
	if !startLon.Before(checkEnd) {
		prices, _ := c.cache.GetPricesInRange(loc, startLon, endLon, startLon, startLon, false)
		return prices, nil
	}

	if prices, allCovered := c.cache.GetPricesInRange(loc, startLon, endLon, startLon, checkEnd, false); allCovered && len(prices) > 0 {
		return prices, nil
	}

	fetchStart := startLon
	if fetchStart.After(today) && fetchStart.Before(tomorrowEnd) {
		fetchStart = today
	}
	fetchEnd := endLon
	if fetchEnd.After(today) && fetchEnd.Before(tomorrowEnd) {
		fetchEnd = tomorrowEnd
	}

	fetchCheckEnd := fetchEnd
	if fetchCheckEnd.After(expectedEnd) {
		fetchCheckEnd = expectedEnd
	}

	type octopusFetchResult struct {
		states        []types.PriceState
		fetchErr      error
		hasTodaySlots bool
	}

	cooldownKey := "future_" + loc
	sfKey := fmt.Sprintf("prices_%s_%d_%d", loc, fetchStart.Unix(), fetchEnd.Unix())
	res, err, _ := c.cache.sfGroup.Do(sfKey, func() (any, error) {
		if _, allCovered := c.cache.GetPricesInRange(loc, fetchStart, fetchEnd, fetchStart, fetchCheckEnd, false); allCovered {
			return octopusFetchResult{states: c.cache.GetRange(loc, fetchStart, fetchEnd)}, nil
		}

		// Check 5-minute cooldown before LoadDB even when len(prices) == 0 (e.g. after 22:30 / 23:00 UK time)
		// to prevent repeated Firestore reads and Octopus API queries during delayed next-day publication.
		_, prePublishCovered := c.cache.GetPricesInRange(loc, fetchStart, todayPublishEnd, fetchStart, todayPublishEnd, false)
		if _, cooling := c.cache.InCooldown(cooldownKey, 5*time.Minute); fetchCheckEnd.After(todayPublishEnd) && cooling && (!fetchStart.Before(todayPublishEnd) || prePublishCovered) {
			return octopusFetchResult{states: c.cache.GetRange(loc, fetchStart, fetchEnd)}, nil
		}

		// 1. Check database first which retrieves a wider range than we want
		dbLoaded, dbErr := c.cache.LoadDB(ctx, loc, fetchStart, fetchEnd)
		if dbErr != nil {
			log.Ctx(ctx).WarnContext(ctx, "failed to get octopus prices from database",
				slog.String("utilityID", "octopus_"+loc),
				slog.Any("error", dbErr),
			)
		}
		combined := append(c.cache.GetRange(loc, fetchStart, fetchEnd), dbLoaded...)
		if _, allCovered := filterAndCheckStateSlice(combined, fetchStart, fetchEnd, fetchStart, fetchCheckEnd, 30*time.Minute, lonLocation, false); allCovered {
			return octopusFetchResult{states: combined}, nil
		}

		// 2. Fetch from Octopus API
		fetched, fetchErr := c.fetchOctopusRates(ctx, loc, fetchStart, fetchEnd)
		_, hasTodaySlots := c.cache.LatestSlotBefore(loc, today, todayPublishEnd)
		if (fetchErr == nil || len(combined) > 0 || hasTodaySlots) && nowLon.Hour() >= 16 && !fetchEnd.Before(tomorrowPublishEnd) {
			c.cache.MarkCooldown(cooldownKey)
		}
		if fetchErr != nil {
			return octopusFetchResult{
				states:        combined,
				fetchErr:      fetchErr,
				hasTodaySlots: hasTodaySlots,
			}, nil
		}

		return octopusFetchResult{states: append(combined, pricesToStates(fetched, true, c.now())...)}, nil
	})
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, nil
	}
	fr := res.(octopusFetchResult)
	prices, _ := filterAndCheckStateSlice(fr.states, startLon, endLon, startLon, checkEnd, 30*time.Minute, lonLocation, false)
	if fr.fetchErr != nil {
		if len(prices) > 0 || (!startLon.Before(todayPublishEnd) && fr.hasTodaySlots) {
			log.Ctx(ctx).WarnContext(ctx, "failed to refresh octopus prices from api, using cached prices",
				slog.String("location", loc),
				slog.Any("error", fr.fetchErr),
			)
			return prices, nil
		}
		return nil, fr.fetchErr
	}
	return prices, nil
}
