package utility

import (
	"fmt"
	"time"

	"github.com/raterudder/raterudder/pkg/common"
)

func mustLoadLocation(tz, label string) *time.Location {
	loc, err := common.LoadLocation(tz)
	if err != nil {
		panic(fmt.Errorf("failed to load %s time location: %w", label, err))
	}
	return loc
}

var (
	// PJM uses Eastern Time
	// Duke uses Eastern Time
	// Georgia Power uses Eastern Time
	etLocation = mustLoadLocation("America/New_York", "eastern")

	// MISO uses Eastern Standard Time (no DST)
	estLocation = time.FixedZone("EST", -5*60*60)

	// ComEd uses Central Time
	// Xcel uses Central Time
	ctLocation = mustLoadLocation("America/Chicago", "central")

	// SCE uses Pacific Time
	// PGE uses Pacific Time
	ptLocation = mustLoadLocation("America/Los_Angeles", "pacific")

	// Rocky Mountain Power uses Mountain Time
	mtLocation = mustLoadLocation("America/Denver", "mountain")

	// Salt River Project uses Mountain Standard Time (no DST)
	mstLocation = mustLoadLocation("America/Phoenix", "Arizona")

	// Hawaiian Electric uses Hawaii Time (no DST)
	hstLocation = mustLoadLocation("Pacific/Honolulu", "Hawaii")

	bneLocation = mustLoadLocation("Australia/Brisbane", "Brisbane")
	melLocation = mustLoadLocation("Australia/Melbourne", "Melbourne")
	sydLocation = mustLoadLocation("Australia/Sydney", "Sydney")
	lonLocation = mustLoadLocation("Europe/London", "London")
)
