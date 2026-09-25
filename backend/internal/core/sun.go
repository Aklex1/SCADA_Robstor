package core

import (
	"math"
	"time"
)

// SunTimes returns sunrise and sunset (local time of `day`) for the site coordinates.
// NOAA solar position algorithm (accuracy ~1 min), standard zenith 90.833°.
// ok=false for polar day/night (not the case for the site, kept for safety).
func SunTimes(day time.Time, lat, lon float64) (rise, set time.Time, ok bool) {
	loc := day.Location()
	d := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, loc)
	n := float64(d.YearDay())
	rad := math.Pi / 180

	calc := func(rising bool) (time.Time, bool) {
		lngHour := lon / 15
		t := n + ((6 - lngHour) / 24)
		if !rising {
			t = n + ((18 - lngHour) / 24)
		}
		M := 0.9856*t - 3.289
		L := M + 1.916*math.Sin(M*rad) + 0.020*math.Sin(2*M*rad) + 282.634
		L = math.Mod(L+360, 360)
		RA := math.Atan(0.91764*math.Tan(L*rad)) / rad
		RA = math.Mod(RA+360, 360)
		RA += math.Floor(L/90)*90 - math.Floor(RA/90)*90
		RA /= 15
		sinDec := 0.39782 * math.Sin(L*rad)
		cosDec := math.Cos(math.Asin(sinDec))
		cosH := (math.Cos(90.833*rad) - sinDec*math.Sin(lat*rad)) / (cosDec * math.Cos(lat*rad))
		if cosH > 1 || cosH < -1 {
			return time.Time{}, false
		}
		var H float64
		if rising {
			H = 360 - math.Acos(cosH)/rad
		} else {
			H = math.Acos(cosH) / rad
		}
		H /= 15
		T := H + RA - 0.06571*t - 6.622
		UT := math.Mod(T-lngHour+48, 24)
		mid := time.Date(d.Year(), d.Month(), d.Day(), 0, 0, 0, 0, time.UTC)
		return mid.Add(time.Duration(UT * float64(time.Hour))).In(loc), true
	}
	r, ok1 := calc(true)
	s, ok2 := calc(false)
	// UT may wrap to the previous/next day in far-east zones: align to the local day
	align := func(x time.Time) time.Time {
		for x.YearDay() != d.YearDay() || x.Year() != d.Year() {
			if x.Before(d) {
				x = x.Add(24 * time.Hour)
			} else {
				x = x.Add(-24 * time.Hour)
			}
		}
		return x
	}
	if ok1 {
		r = align(r)
	}
	if ok2 {
		s = align(s)
	}
	return r, s, ok1 && ok2
}
