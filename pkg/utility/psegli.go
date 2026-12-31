package utility

// Tariff Audit Metadata
// - Provider(s): psegli (PSEG Long Island (PSEGLI))
// - Official Sources:
//   - https://www.psegliny.com/aboutpseglongisland/ratesandtariffs/rateinformation
//   - https://www.lipower.org/wp-content/uploads/2026/10/LIPA-Tariff-October-2026-linked.pdf
//   - https://www.lipower.org/tariff-statements-psc/
//   - https://www.lipower.org/wp-content/uploads/2026/11/Power-Supply-Charge-Statement-119.pdf
//   - https://www.lipower.org/wp-content/uploads/2026/11/Power-Supply-Charge-Statement-120.pdf
//   - https://www.lipower.org/wp-content/uploads/2025/12/Stat_DER12.pdf
//   - https://www.lipower.org/wp-content/uploads/2026/11/Stat_SC-31.pdf
//   - https://www.lipower.org/wp-content/uploads/2026/11/11.19.2026-Annual-Rate-Update-Memo.pdf
//   - https://www.lipower.org/wp-content/uploads/2026/12/Attachment-1-Budget.pdf
//   - https://www.lipower.org/wp-content/uploads/2026/12/LIPA-2027-Adopted-Budget-One-Pager.pdf
//   - LIPA Tariff for Electric Service: Section I.C.15, Leaves 34F-34F-2 (Phase One 1:1 net metering), Leaves 166-169 (TOU Power Supply Charge factors), Section VII.F, Leaf 182C (DER Cost Recovery Rate applicability), Service Classification No. 1 - Residential Service (Rates 180, 194, and 195 on Leaf 184 / Twentieth Revised Leaf 184 eff. 2027-01-01; Rate 580 on Leaf 185 / Twentieth Revised Leaf 185 eff. 2027-01-01; Special Provisions on Leaf 187), and Service Classification No. 1-VTOU - Voluntary Residential Service with Time-of-Use Rates (Rates 190-193, Leaves 196C-196D / Sixth Revised Leaves 196C-196D eff. 2027-01-01)
// - Effective Window: 2026-01-01 through until superseded (monthly 2026 Statements 109-PSC through 120-PSC; Dec 2026 $0.124814/kWh carried through 2027-12-31; adopted 2027 delivery rates eff. 2027-01-01)
// - Revision Cadence: Monthly (LIPA Power Supply Charge statements) & Annual (Jan 1 LIPA base delivery and DER revisions)
// - Next Audit Due: 2027-01-02 (Check Statement 121-PSC for Jan 2027 supply and 2027 DER, RDM, and DSA statements)
// - Last Verified: 2026-12-24
// - Modeling Notes: Bundles LIPA base volumetric Energy Delivery Charges (Tier 1 <= 250 kWh/mo $0.1064/kWh in 2026 and $0.1095/kWh in 2027 on Rates 180 and 580; $0.240328/kWh bundled flat in 2027 with Statement 120-PSC and Statement 12-DER carried forward), monthly Power Supply Charges scaled by Leaves 166-169 TOU factors rounded to 6 decimals, and mandatory $0.006014/kWh DER Cost Recovery Rate (Statement 12-DER); excludes daily fixed Service Charge ($0.5800/day in 2027), net-zero Statement 31-SC securitization/offset charges, and riders below 1% or $0.0025/kWh; 1:1 kWh net metering.

import (
	"math"
	"time"

	"github.com/raterudder/raterudder/pkg/types"
)

const (
	// psegliDERDollarsPerKWH is the mandatory residential DER Cost Recovery Rate
	// from LIPA Statement No. 12-DER effective January 1, 2026.
	psegliDERDollarsPerKWH = 0.006014

	// psegliDec2026BasePSCDollarsPerKWH is the December 2026 base Power Supply Charge
	// from LIPA Statement No. 120-PSC, carried forward across 2027 until superseded.
	psegliDec2026BasePSCDollarsPerKWH = 0.124814

	// psegliFlatTier1DeliveryDollarsPerKWH is the 2026 Tier 1 (<= 250 kWh/mo) volumetric
	// delivery charge for Rates 180 and 580 from LIPA Tariff Leaves 184, 185, and 187.
	psegliFlatTier1DeliveryDollarsPerKWH = 0.1064

	// psegli2027FlatTier1DeliveryDollarsPerKWH is the 2027 Tier 1 (<= 250 kWh/mo) volumetric
	// delivery charge for Rates 180 and 580 from LIPA Twentieth Revised Leaves 184 and 185
	// effective January 1, 2027.
	psegli2027FlatTier1DeliveryDollarsPerKWH = 0.1095
)

// psegliBasePSCDollarsPerKWH returns the monthly LIPA base Power Supply Charge ($/kWh)
// from Statements 109-PSC through 120-PSC for 2026, carrying Statement 120-PSC forward for 2027.
func psegliBasePSCDollarsPerKWH(year int, month time.Month) float64 {
	if year == 2026 {
		switch month {
		case time.January:
			return 0.129777
		case time.February:
			return 0.146948
		case time.March:
			return 0.165666
		case time.April:
			return 0.165927
		case time.May:
			return 0.160182
		case time.June:
			return 0.151767
		case time.July:
			return 0.133723
		case time.August:
			return 0.116387
		case time.September:
			return 0.139822
		case time.October:
			return 0.139200
		case time.November:
			return 0.142906
		case time.December:
			return psegliDec2026BasePSCDollarsPerKWH
		}
	}
	return psegliDec2026BasePSCDollarsPerKWH
}

// psegliBundledDollarsPerKWH sums base delivery, scaled supply rounded to 6 decimals
// per LIPA Tariff Leaves 166-169, and the mandatory DER rate.
func psegliBundledDollarsPerKWH(deliveryDollarsPerKWH, basePSCDollarsPerKWH, supplyFactor float64) float64 {
	scaledSupplyDollarsPerKWH := math.Round(basePSCDollarsPerKWH*supplyFactor*1e6) / 1e6
	return math.Round((deliveryDollarsPerKWH+scaledSupplyDollarsPerKWH+psegliDERDollarsPerKWH)*1e6) / 1e6
}

// shiftPSEGLIWeekendHoliday shifts Saturday holidays to Friday, and Sunday holidays to Monday.
func shiftPSEGLIWeekendHoliday(t time.Time) time.Time {
	switch t.Weekday() {
	case time.Saturday:
		return t.AddDate(0, 0, -1)
	case time.Sunday:
		return t.AddDate(0, 0, 1)
	default:
		return t
	}
}

// getPSEGLIHolidays returns observed federal holidays for PSEG Long Island.
func getPSEGLIHolidays(year int) []string {
	holidays := []time.Time{
		shiftPSEGLIWeekendHoliday(newYearsDay(year)),
		martinLutherKingDay(year),
		presidentsDay(year),
		memorialDay(year),
		shiftPSEGLIWeekendHoliday(juneteenth(year)),
		shiftPSEGLIWeekendHoliday(independenceDay(year)),
		laborDay(year),
		columbusDay(year),
		shiftPSEGLIWeekendHoliday(veteransDay(year)),
		thanksgivingDay(year),
		shiftPSEGLIWeekendHoliday(christmasDay(year)),
		shiftPSEGLIWeekendHoliday(newYearsDay(year + 1)),
	}
	return formatHolidays(holidays, year)
}

func psegliIsSummer(month time.Month) bool {
	return month >= time.June && month <= time.September
}

func psegliVMRPSeason(month time.Month) string {
	switch month {
	case time.June, time.July, time.August, time.September:
		return "Summer"
	case time.April, time.May, time.October, time.November:
		return "Shoulder"
	default:
		return "Winter"
	}
}

// psegliPeriods generates bundled monthly pricing periods for PSEG Long Island (PSEGLI).
func psegliPeriods(plan string, opts types.UtilityRateOptions, years []int) []types.UtilityFeesPeriod {
	var periods []types.UtilityFeesPeriod

	for _, year := range years {
		holidays := getPSEGLIHolidays(year)
		var simplified []touSimplifiedPeriod

		for month := time.January; month <= time.December; month++ {
			basePSC := psegliBasePSCDollarsPerKWH(year, month)

			switch plan {
			case "psegli_180":
				// Rate 180: Residential Service (Flat, Tier 1 <= 250 kWh/mo delivery $0.1064 in 2026, $0.1095 in 2027 + 1.0x PSC + DER)
				flatDeliveryDollarsPerKWH := psegliFlatTier1DeliveryDollarsPerKWH
				if year >= 2027 {
					flatDeliveryDollarsPerKWH = psegli2027FlatTier1DeliveryDollarsPerKWH
				}
				bundled := psegliBundledDollarsPerKWH(flatDeliveryDollarsPerKWH, basePSC, 1.0)
				simplified = append(simplified, touSimplifiedPeriod{
					Year:               year,
					MonthStart:         month,
					MonthEnd:           month,
					OtherDollarsPerKWH: bundled,
					OtherDescription:   "PSEGLI Rate 180 Bundled Energy Rate",
				})

			case "psegli_580":
				// Rate 580: Residential Space Heating (Flat, Tier 1 <= 250 kWh/mo delivery $0.1064 in 2026, $0.1095 in 2027 + 1.0x PSC + DER)
				flatDeliveryDollarsPerKWH := psegliFlatTier1DeliveryDollarsPerKWH
				if year >= 2027 {
					flatDeliveryDollarsPerKWH = psegli2027FlatTier1DeliveryDollarsPerKWH
				}
				bundled := psegliBundledDollarsPerKWH(flatDeliveryDollarsPerKWH, basePSC, 1.0)
				simplified = append(simplified, touSimplifiedPeriod{
					Year:               year,
					MonthStart:         month,
					MonthEnd:           month,
					OtherDollarsPerKWH: bundled,
					OtherDescription:   "PSEGLI Rate 580 Bundled Energy Rate",
				})

			case "psegli_194":
				// Rate 194: Residential, Time-of-Day, Off-Peak
				// Summer (June 1 - Sept 30): Peak weekdays 3 PM - 7 PM (delivery $0.2217 in 2026 / $0.2282 in 2027, supply 1.9505x), Off-Peak all other hours (delivery $0.1093 in 2026 / $0.1125 in 2027, supply 0.83x)
				// Winter (Oct 1 - May 31): Peak weekdays 3 PM - 7 PM (delivery $0.1885 in 2026 / $0.1940 in 2027, supply 2.1340x), Off-Peak all other hours (delivery $0.0929 in 2026 / $0.0956 in 2027, supply 0.83x)
				peakHours := []types.UtilityHourPeriod{{HourStart: 15, HourEnd: 19}}
				season := "Winter"
				peakDeliveryDollarsPerKWH := 0.1885
				peakSupplyFactor := 2.1340
				offPeakDeliveryDollarsPerKWH := 0.0929
				if year >= 2027 {
					peakDeliveryDollarsPerKWH = 0.1940
					offPeakDeliveryDollarsPerKWH = 0.0956
				}
				if psegliIsSummer(month) {
					season = "Summer"
					peakDeliveryDollarsPerKWH = 0.2217
					peakSupplyFactor = 1.9505
					offPeakDeliveryDollarsPerKWH = 0.1093
					if year >= 2027 {
						peakDeliveryDollarsPerKWH = 0.2282
						offPeakDeliveryDollarsPerKWH = 0.1125
					}
				}
				peakRate := psegliBundledDollarsPerKWH(peakDeliveryDollarsPerKWH, basePSC, peakSupplyFactor)
				offPeakRate := psegliBundledDollarsPerKWH(offPeakDeliveryDollarsPerKWH, basePSC, 0.83)

				simplified = append(simplified,
					touSimplifiedPeriod{
						Year:               year,
						MonthStart:         month,
						MonthEnd:           month,
						SpecificDates:      holidays,
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakRate,
						OtherDescription:   "PSEGLI Rate 194 " + season + " Holiday Off-Peak",
					},
					touSimplifiedPeriod{
						Year:             year,
						MonthStart:       month,
						MonthEnd:         month,
						SpecificDates:    holidays,
						SpecificDatesNot: true,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "On-Peak",
								Hours:         peakHours,
								Weekday:       true,
								DollarsPerKWH: peakRate,
								Description:   "PSEGLI Rate 194 " + season + " Weekday On-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakRate,
						OtherDescription:   "PSEGLI Rate 194 " + season + " Off-Peak",
					},
				)

			case "psegli_195":
				// Rate 195: Residential, Time-of-Day, Super Off-Peak
				// Summer (June 1 - Sept 30): Super Off-Peak 10 PM - 6 AM (delivery $0.0452 in 2026 / $0.0465 in 2027, supply 0.6x), Peak weekdays 3 PM - 7 PM (delivery $0.2979 in 2026 / $0.3066 in 2027, supply 1.7419x), Off-Peak all other hours (delivery $0.1388 in 2026 / $0.1429 in 2027, supply 1.0x)
				// Winter (Oct 1 - May 31): Super Off-Peak 10 PM - 6 AM (delivery $0.0450 in 2026 / $0.0463 in 2027, supply 0.6x), Peak weekdays 3 PM - 7 PM (delivery $0.2440 in 2026 / $0.2511 in 2027, supply 1.9688x), Off-Peak all other hours (delivery $0.0929 in 2026 / $0.0956 in 2027, supply 1.0x)
				peakHours := []types.UtilityHourPeriod{{HourStart: 15, HourEnd: 19}}
				superOffPeakHours := []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 24}, {HourStart: 0, HourEnd: 6}}
				season := "Winter"
				superOffPeakDeliveryDollarsPerKWH := 0.0450
				peakDeliveryDollarsPerKWH := 0.2440
				peakSupplyFactor := 1.9688
				offPeakDeliveryDollarsPerKWH := 0.0929
				if year >= 2027 {
					superOffPeakDeliveryDollarsPerKWH = 0.0463
					peakDeliveryDollarsPerKWH = 0.2511
					offPeakDeliveryDollarsPerKWH = 0.0956
				}
				if psegliIsSummer(month) {
					season = "Summer"
					superOffPeakDeliveryDollarsPerKWH = 0.0452
					peakDeliveryDollarsPerKWH = 0.2979
					peakSupplyFactor = 1.7419
					offPeakDeliveryDollarsPerKWH = 0.1388
					if year >= 2027 {
						superOffPeakDeliveryDollarsPerKWH = 0.0465
						peakDeliveryDollarsPerKWH = 0.3066
						offPeakDeliveryDollarsPerKWH = 0.1429
					}
				}
				superOffPeakRate := psegliBundledDollarsPerKWH(superOffPeakDeliveryDollarsPerKWH, basePSC, 0.6)
				peakRate := psegliBundledDollarsPerKWH(peakDeliveryDollarsPerKWH, basePSC, peakSupplyFactor)
				offPeakRate := psegliBundledDollarsPerKWH(offPeakDeliveryDollarsPerKWH, basePSC, 1.0)

				simplified = append(simplified,
					touSimplifiedPeriod{
						Year:          year,
						MonthStart:    month,
						MonthEnd:      month,
						SpecificDates: holidays,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Super Off-Peak",
								Hours:         superOffPeakHours,
								DollarsPerKWH: superOffPeakRate,
								Description:   "PSEGLI Rate 195 " + season + " Holiday Super Off-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakRate,
						OtherDescription:   "PSEGLI Rate 195 " + season + " Holiday Off-Peak",
					},
					touSimplifiedPeriod{
						Year:             year,
						MonthStart:       month,
						MonthEnd:         month,
						SpecificDates:    holidays,
						SpecificDatesNot: true,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Super Off-Peak",
								Hours:         superOffPeakHours,
								DollarsPerKWH: superOffPeakRate,
								Description:   "PSEGLI Rate 195 " + season + " Super Off-Peak",
							},
							{
								Name:          "On-Peak",
								Hours:         peakHours,
								Weekday:       true,
								DollarsPerKWH: peakRate,
								Description:   "PSEGLI Rate 195 " + season + " Weekday On-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakRate,
						OtherDescription:   "PSEGLI Rate 195 " + season + " Off-Peak",
					},
				)

			case "psegli_190":
				// Rate 190: Residential TOU, Short Peak (3 hour)
				// Super Off-Peak: 10 PM - 6 AM everyday (delivery $0.0694 in 2026 / $0.0714 in 2027, supply 0.6x)
				// On-Peak: Weekdays 4 PM - 7 PM (Summer $0.2697/$0.2776, Shoulder $0.1698/$0.1748, Winter $0.2222/$0.2287; supply 2.0885x)
				// Off-Peak: all other times (delivery $0.1157 in 2026 / $0.1191 in 2027, supply 1.0x)
				peakHours := []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 19}}
				superOffPeakHours := []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 24}, {HourStart: 0, HourEnd: 6}}
				season := psegliVMRPSeason(month)
				superOffPeakDeliveryDollarsPerKWH := 0.0694
				offPeakDeliveryDollarsPerKWH := 0.1157
				if year >= 2027 {
					superOffPeakDeliveryDollarsPerKWH = 0.0714
					offPeakDeliveryDollarsPerKWH = 0.1191
				}
				var peakDeliveryDollarsPerKWH float64
				switch season {
				case "Summer":
					peakDeliveryDollarsPerKWH = 0.2697
					if year >= 2027 {
						peakDeliveryDollarsPerKWH = 0.2776
					}
				case "Shoulder":
					peakDeliveryDollarsPerKWH = 0.1698
					if year >= 2027 {
						peakDeliveryDollarsPerKWH = 0.1748
					}
				default:
					peakDeliveryDollarsPerKWH = 0.2222
					if year >= 2027 {
						peakDeliveryDollarsPerKWH = 0.2287
					}
				}
				superOffPeakRate := psegliBundledDollarsPerKWH(superOffPeakDeliveryDollarsPerKWH, basePSC, 0.6)
				peakRate := psegliBundledDollarsPerKWH(peakDeliveryDollarsPerKWH, basePSC, 2.0885)
				offPeakRate := psegliBundledDollarsPerKWH(offPeakDeliveryDollarsPerKWH, basePSC, 1.0)

				simplified = append(simplified,
					touSimplifiedPeriod{
						Year:          year,
						MonthStart:    month,
						MonthEnd:      month,
						SpecificDates: holidays,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Super Off-Peak",
								Hours:         superOffPeakHours,
								DollarsPerKWH: superOffPeakRate,
								Description:   "PSEGLI Rate 190 " + season + " Holiday Super Off-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakRate,
						OtherDescription:   "PSEGLI Rate 190 " + season + " Holiday Off-Peak",
					},
					touSimplifiedPeriod{
						Year:             year,
						MonthStart:       month,
						MonthEnd:         month,
						SpecificDates:    holidays,
						SpecificDatesNot: true,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Super Off-Peak",
								Hours:         superOffPeakHours,
								DollarsPerKWH: superOffPeakRate,
								Description:   "PSEGLI Rate 190 " + season + " Super Off-Peak",
							},
							{
								Name:          "On-Peak",
								Hours:         peakHours,
								Weekday:       true,
								DollarsPerKWH: peakRate,
								Description:   "PSEGLI Rate 190 " + season + " Weekday On-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakRate,
						OtherDescription:   "PSEGLI Rate 190 " + season + " Off-Peak",
					},
				)

			case "psegli_191":
				// Rate 191: Residential TOU, Late Peak (4 hour)
				// Super Off-Peak: 11 PM - 7 AM everyday (delivery $0.0694 in 2026 / $0.0714 in 2027, supply 0.6x)
				// On-Peak: Weekdays 4 PM - 8 PM (Summer $0.2324/$0.2392, Shoulder $0.1466/$0.1509, Winter $0.1862/$0.1916; supply 1.7642x)
				// Off-Peak: all other times (delivery $0.1157 in 2026 / $0.1191 in 2027, supply 1.0x)
				peakHours := []types.UtilityHourPeriod{{HourStart: 16, HourEnd: 20}}
				superOffPeakHours := []types.UtilityHourPeriod{{HourStart: 23, HourEnd: 24}, {HourStart: 0, HourEnd: 7}}
				season := psegliVMRPSeason(month)
				superOffPeakDeliveryDollarsPerKWH := 0.0694
				offPeakDeliveryDollarsPerKWH := 0.1157
				if year >= 2027 {
					superOffPeakDeliveryDollarsPerKWH = 0.0714
					offPeakDeliveryDollarsPerKWH = 0.1191
				}
				var peakDeliveryDollarsPerKWH float64
				switch season {
				case "Summer":
					peakDeliveryDollarsPerKWH = 0.2324
					if year >= 2027 {
						peakDeliveryDollarsPerKWH = 0.2392
					}
				case "Shoulder":
					peakDeliveryDollarsPerKWH = 0.1466
					if year >= 2027 {
						peakDeliveryDollarsPerKWH = 0.1509
					}
				default:
					peakDeliveryDollarsPerKWH = 0.1862
					if year >= 2027 {
						peakDeliveryDollarsPerKWH = 0.1916
					}
				}
				superOffPeakRate := psegliBundledDollarsPerKWH(superOffPeakDeliveryDollarsPerKWH, basePSC, 0.6)
				peakRate := psegliBundledDollarsPerKWH(peakDeliveryDollarsPerKWH, basePSC, 1.7642)
				offPeakRate := psegliBundledDollarsPerKWH(offPeakDeliveryDollarsPerKWH, basePSC, 1.0)

				simplified = append(simplified,
					touSimplifiedPeriod{
						Year:          year,
						MonthStart:    month,
						MonthEnd:      month,
						SpecificDates: holidays,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Super Off-Peak",
								Hours:         superOffPeakHours,
								DollarsPerKWH: superOffPeakRate,
								Description:   "PSEGLI Rate 191 " + season + " Holiday Super Off-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakRate,
						OtherDescription:   "PSEGLI Rate 191 " + season + " Holiday Off-Peak",
					},
					touSimplifiedPeriod{
						Year:             year,
						MonthStart:       month,
						MonthEnd:         month,
						SpecificDates:    holidays,
						SpecificDatesNot: true,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Super Off-Peak",
								Hours:         superOffPeakHours,
								DollarsPerKWH: superOffPeakRate,
								Description:   "PSEGLI Rate 191 " + season + " Super Off-Peak",
							},
							{
								Name:          "On-Peak",
								Hours:         peakHours,
								Weekday:       true,
								DollarsPerKWH: peakRate,
								Description:   "PSEGLI Rate 191 " + season + " Weekday On-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakRate,
						OtherDescription:   "PSEGLI Rate 191 " + season + " Off-Peak",
					},
				)

			case "psegli_192":
				// Rate 192: Residential TOU, Early Peak (4 hour)
				// Super Off-Peak: 10 PM - 6 AM everyday (delivery $0.0694 in 2026 / $0.0714 in 2027, supply 0.6x)
				// On-Peak: Weekdays 3 PM - 7 PM (Summer $0.2336/$0.2404, Shoulder $0.1578/$0.1624, Winter $0.1972/$0.2030; supply 1.8582x)
				// Off-Peak: all other times (delivery $0.1157 in 2026 / $0.1191 in 2027, supply 1.0x)
				peakHours := []types.UtilityHourPeriod{{HourStart: 15, HourEnd: 19}}
				superOffPeakHours := []types.UtilityHourPeriod{{HourStart: 22, HourEnd: 24}, {HourStart: 0, HourEnd: 6}}
				season := psegliVMRPSeason(month)
				superOffPeakDeliveryDollarsPerKWH := 0.0694
				offPeakDeliveryDollarsPerKWH := 0.1157
				if year >= 2027 {
					superOffPeakDeliveryDollarsPerKWH = 0.0714
					offPeakDeliveryDollarsPerKWH = 0.1191
				}
				var peakDeliveryDollarsPerKWH float64
				switch season {
				case "Summer":
					peakDeliveryDollarsPerKWH = 0.2336
					if year >= 2027 {
						peakDeliveryDollarsPerKWH = 0.2404
					}
				case "Shoulder":
					peakDeliveryDollarsPerKWH = 0.1578
					if year >= 2027 {
						peakDeliveryDollarsPerKWH = 0.1624
					}
				default:
					peakDeliveryDollarsPerKWH = 0.1972
					if year >= 2027 {
						peakDeliveryDollarsPerKWH = 0.2030
					}
				}
				superOffPeakRate := psegliBundledDollarsPerKWH(superOffPeakDeliveryDollarsPerKWH, basePSC, 0.6)
				peakRate := psegliBundledDollarsPerKWH(peakDeliveryDollarsPerKWH, basePSC, 1.8582)
				offPeakRate := psegliBundledDollarsPerKWH(offPeakDeliveryDollarsPerKWH, basePSC, 1.0)

				simplified = append(simplified,
					touSimplifiedPeriod{
						Year:          year,
						MonthStart:    month,
						MonthEnd:      month,
						SpecificDates: holidays,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Super Off-Peak",
								Hours:         superOffPeakHours,
								DollarsPerKWH: superOffPeakRate,
								Description:   "PSEGLI Rate 192 " + season + " Holiday Super Off-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakRate,
						OtherDescription:   "PSEGLI Rate 192 " + season + " Holiday Off-Peak",
					},
					touSimplifiedPeriod{
						Year:             year,
						MonthStart:       month,
						MonthEnd:         month,
						SpecificDates:    holidays,
						SpecificDatesNot: true,
						HoursAndDays: []touSimplifiedHoursAndDays{
							{
								Name:          "Super Off-Peak",
								Hours:         superOffPeakHours,
								DollarsPerKWH: superOffPeakRate,
								Description:   "PSEGLI Rate 192 " + season + " Super Off-Peak",
							},
							{
								Name:          "On-Peak",
								Hours:         peakHours,
								Weekday:       true,
								DollarsPerKWH: peakRate,
								Description:   "PSEGLI Rate 192 " + season + " Weekday On-Peak",
							},
						},
						OtherName:          "Off-Peak",
						OtherDollarsPerKWH: offPeakRate,
						OtherDescription:   "PSEGLI Rate 192 " + season + " Off-Peak",
					},
				)

			case "psegli_193":
				// Rate 193: Residential TOU, Overnight
				// Night: 11 PM - 6 AM everyday (delivery $0.0694 in 2026 / $0.0714 in 2027, supply 0.6x)
				// Day: 6 AM - 11 PM everyday (Summer $0.1438/$0.1480, Winter $0.1173/$0.1207; supply 1.1342x)
				nightHours := []types.UtilityHourPeriod{{HourStart: 23, HourEnd: 24}, {HourStart: 0, HourEnd: 6}}
				season := "Winter"
				nightDeliveryDollarsPerKWH := 0.0694
				dayDeliveryDollarsPerKWH := 0.1173
				if year >= 2027 {
					nightDeliveryDollarsPerKWH = 0.0714
					dayDeliveryDollarsPerKWH = 0.1207
				}
				if psegliIsSummer(month) {
					season = "Summer"
					dayDeliveryDollarsPerKWH = 0.1438
					if year >= 2027 {
						dayDeliveryDollarsPerKWH = 0.1480
					}
				}
				nightRate := psegliBundledDollarsPerKWH(nightDeliveryDollarsPerKWH, basePSC, 0.6)
				dayRate := psegliBundledDollarsPerKWH(dayDeliveryDollarsPerKWH, basePSC, 1.1342)

				simplified = append(simplified, touSimplifiedPeriod{
					Year:       year,
					MonthStart: month,
					MonthEnd:   month,
					HoursAndDays: []touSimplifiedHoursAndDays{
						{
							Name:          "Super Off-Peak",
							Hours:         nightHours,
							DollarsPerKWH: nightRate,
							Description:   "PSEGLI Rate 193 " + season + " Night",
						},
					},
					OtherName:          "Off-Peak",
					OtherDollarsPerKWH: dayRate,
					OtherDescription:   "PSEGLI Rate 193 " + season + " Day",
				})
			}
		}

		periods = append(periods, buildPeriods(etLocation, simplified)...)
	}

	return periods
}

// psegliUtilityInfo returns the metadata and rates for PSEG Long Island.
func psegliUtilityInfo() types.UtilityProviderInfo {
	psegliOptions := []types.UtilityRateOption{
		{
			Field:       "netMeteringCredits",
			Name:        "Net Metering",
			Type:        types.UtilityOptionTypeSwitch,
			Description: "PSEG Long Island net metering tracks energy exports as kWh 1:1 credits.",
			Default:     true,
			Hidden:      true,
		},
	}

	return types.UtilityProviderInfo{
		ID:   "psegli",
		Name: "PSEG Long Island (PSEGLI)",
		Rates: []types.UtilityRateInfo{
			{
				ID:      "psegli_180",
				Name:    "Residential Service (Rate 180)",
				Options: psegliOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psegliPeriods("psegli_180", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "psegli_580",
				Name:    "Residential Space Heating (Rate 580)",
				Options: psegliOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psegliPeriods("psegli_580", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "psegli_194",
				Name:    "Residential, Time-of-Day, Off-Peak (Rate 194)",
				Options: psegliOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psegliPeriods("psegli_194", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "psegli_195",
				Name:    "Residential, Time-of-Day, Super Off-Peak (Rate 195)",
				Options: psegliOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psegliPeriods("psegli_195", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "psegli_190",
				Name:    "Residential TOU, Short Peak (3 hour) (Rate 190)",
				Options: psegliOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psegliPeriods("psegli_190", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "psegli_191",
				Name:    "Residential TOU, Late Peak (4 hour) (Rate 191)",
				Options: psegliOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psegliPeriods("psegli_191", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "psegli_192",
				Name:    "Residential TOU, Early Peak (4 hour) (Rate 192)",
				Options: psegliOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psegliPeriods("psegli_192", opts, []int{2026, 2027}), nil
				},
			},
			{
				ID:      "psegli_193",
				Name:    "Residential TOU, Overnight (Rate 193)",
				Options: psegliOptions,
				GetFees: func(opts types.UtilityRateOptions) ([]types.UtilityFeesPeriod, error) {
					return psegliPeriods("psegli_193", opts, []int{2026, 2027}), nil
				},
			},
		},
	}
}
