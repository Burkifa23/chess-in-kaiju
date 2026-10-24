package accounts

import "math"

// Outcome is one game in a rating period: the opponent's rating and RD
// before the period, and our score (1 win, 0.5 draw, 0 loss).
type Outcome struct {
	Rating, RD, Score float64
}

// tau constrains how fast volatility changes (Glickman suggests 0.3-1.2).
const tau = 0.5

// glickoScale converts between the Glicko and Glicko-2 scales.
const glickoScale = 173.7178

// Glicko2 returns a player's new rating, RD and volatility after a rating
// period, following Glickman's "Example of the Glicko-2 system" step by step.
// ponytail: every rated game is its own rating period; batch games per
// period if ratings need to be less jumpy for very active players.
func Glicko2(rating, rd, vol float64, games []Outcome) (float64, float64, float64) {
	mu := (rating - 1500) / glickoScale
	phi := rd / glickoScale
	if len(games) == 0 { // step 6 only: uncertainty grows with time
		return rating, math.Sqrt(phi*phi+vol*vol) * glickoScale, vol
	}

	g := func(phi float64) float64 { return 1 / math.Sqrt(1+3*phi*phi/(math.Pi*math.Pi)) }
	var vInv, delta float64
	for _, o := range games {
		muJ, phiJ := (o.Rating-1500)/glickoScale, o.RD/glickoScale
		e := 1 / (1 + math.Exp(-g(phiJ)*(mu-muJ)))
		vInv += g(phiJ) * g(phiJ) * e * (1 - e)
		delta += g(phiJ) * (o.Score - e)
	}
	v := 1 / vInv
	delta *= v

	// Step 5: the new volatility, by the Illinois algorithm.
	a := math.Log(vol * vol)
	f := func(x float64) float64 {
		ex := math.Exp(x)
		return ex*(delta*delta-phi*phi-v-ex)/(2*math.Pow(phi*phi+v+ex, 2)) - (x-a)/(tau*tau)
	}
	A, B := a, 0.0
	if delta*delta > phi*phi+v {
		B = math.Log(delta*delta - phi*phi - v)
	} else {
		k := 1.0
		for f(a-k*tau) < 0 {
			k++
		}
		B = a - k*tau
	}
	fA, fB := f(A), f(B)
	for math.Abs(B-A) > 1e-6 {
		C := A + (A-B)*fA/(fB-fA)
		fC := f(C)
		if fC*fB <= 0 {
			A, fA = B, fB
		} else {
			fA /= 2
		}
		B, fB = C, fC
	}
	newVol := math.Exp(A / 2)

	// Steps 6-8: new RD and rating.
	phiStar := math.Sqrt(phi*phi + newVol*newVol)
	newPhi := 1 / math.Sqrt(1/(phiStar*phiStar)+1/v)
	newMu := mu + newPhi*newPhi*delta/v
	return newMu*glickoScale + 1500, newPhi * glickoScale, newVol
}
