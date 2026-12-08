package shared

// Spot describes a surf break. FacingDeg is the compass direction the beach faces
// (the direction a swell must come FROM to hit it head-on). Values here are
// approximate and meant for the demo; adjust them for your local breaks.
type Spot struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Lat         float64 `json:"lat"`
	Lon         float64 `json:"lon"`
	FacingDeg   float64 `json:"facing_deg"`
	TideStation string  `json:"tide_station"` // NOAA CO-OPS station id
	TZ          string  `json:"tz"`
}

// Spots is the built-in spot list. Tide stations: 8531680 = Sandy Hook, NJ;
// 8534720 = Atlantic City, NJ; 9410580 = Newport Bay Entrance, CA.
// A tide station must be a reference (harmonic) station: subordinate stations,
// such as San Clemente (TWC0419), have no hourly predictions.
var Spots = map[string]Spot{
	"belmar": {
		ID: "belmar", Name: "Belmar, NJ",
		Lat: 40.1784, Lon: -74.0118, FacingDeg: 95,
		TideStation: "8531680", TZ: "America/New_York",
	},
	"manasquan": {
		ID: "manasquan", Name: "Manasquan Inlet, NJ",
		Lat: 40.1027, Lon: -74.0335, FacingDeg: 100,
		TideStation: "8531680", TZ: "America/New_York",
	},
	"ocean-city": {
		ID: "ocean-city", Name: "Ocean City, NJ",
		Lat: 39.2776, Lon: -74.5746, FacingDeg: 120,
		TideStation: "8534720", TZ: "America/New_York",
	},
	"doheny": {
		ID: "doheny", Name: "Doheny State Beach, CA",
		Lat: 33.4606, Lon: -117.6837, FacingDeg: 200,
		TideStation: "9410580", TZ: "America/Los_Angeles",
	},
	"san-onofre": {
		ID: "san-onofre", Name: "San Onofre, CA",
		Lat: 33.3780, Lon: -117.5740, FacingDeg: 225,
		TideStation: "9410580", TZ: "America/Los_Angeles",
	},
}
