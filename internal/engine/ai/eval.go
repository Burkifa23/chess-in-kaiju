package ai

import (
	"math/bits"

	"chessinkaiju/internal/engine"
)

// PeSTO material and piece-square tables (Ronald Friederich, via
// chessprogramming.org), tapered between middlegame and endgame by phase.
// Tables are written as seen from White with rank 8 on the first row.
var (
	mgValue    = [6]int{82, 337, 365, 477, 1025, 0}
	egValue    = [6]int{94, 281, 297, 512, 936, 0}
	pieceValue = mgValue // move ordering
	phaseInc   = [6]int{0, 1, 1, 2, 4, 0}
)

const maxPhase = 24

var mgPST = [6][64]int{
	{
		0, 0, 0, 0, 0, 0, 0, 0,
		98, 134, 61, 95, 68, 126, 34, -11,
		-6, 7, 26, 31, 65, 56, 25, -20,
		-14, 13, 6, 21, 23, 12, 17, -23,
		-27, -2, -5, 12, 17, 6, 10, -25,
		-26, -4, -4, -10, 3, 3, 33, -12,
		-35, -1, -20, -23, -15, 24, 38, -22,
		0, 0, 0, 0, 0, 0, 0, 0,
	},
	{
		-167, -89, -34, -49, 61, -97, -15, -107,
		-73, -41, 72, 36, 23, 62, 7, -17,
		-47, 60, 37, 65, 84, 129, 73, 44,
		-9, 17, 19, 53, 37, 69, 18, 22,
		-13, 4, 16, 13, 28, 19, 21, -8,
		-23, -9, 12, 10, 19, 17, 25, -16,
		-29, -53, -12, -3, -1, 18, -14, -19,
		-105, -21, -58, -33, -17, -28, -19, -23,
	},
	{
		-29, 4, -82, -37, -25, -42, 7, -8,
		-26, 16, -18, -13, 30, 59, 18, -47,
		-16, 37, 43, 40, 35, 50, 37, -2,
		-4, 5, 19, 50, 37, 37, 7, -2,
		-6, 13, 13, 26, 34, 12, 10, 4,
		0, 15, 15, 15, 14, 27, 18, 10,
		4, 15, 16, 0, 7, 21, 33, 1,
		-33, -3, -14, -21, -13, -12, -39, -21,
	},
	{
		32, 42, 32, 51, 63, 9, 31, 43,
		27, 32, 58, 62, 80, 67, 26, 44,
		-5, 19, 26, 36, 17, 45, 61, 16,
		-24, -11, 7, 26, 24, 35, -8, -20,
		-36, -26, -12, -1, 9, -7, 6, -23,
		-45, -25, -16, -17, 3, 0, -5, -33,
		-44, -16, -20, -9, -1, 11, -6, -71,
		-19, -13, 1, 17, 16, 7, -37, -26,
	},
	{
		-28, 0, 29, 12, 59, 44, 43, 45,
		-24, -39, -5, 1, -16, 57, 28, 54,
		-13, -17, 7, 8, 29, 56, 47, 57,
		-27, -27, -16, -16, -1, 17, -2, 1,
		-9, -26, -9, -10, -2, -4, 3, -3,
		-14, 2, -11, -2, -5, 2, 14, 5,
		-35, -8, 11, 2, 8, 15, -3, 1,
		-1, -18, -9, 10, -15, -25, -31, -50,
	},
	{
		-65, 23, 16, -15, -56, -34, 2, 13,
		29, -1, -20, -7, -8, -4, -38, -29,
		-9, 24, 2, -16, -20, 6, 22, -22,
		-17, -20, -12, -27, -30, -25, -14, -36,
		-49, -1, -27, -39, -46, -44, -33, -51,
		-14, -14, -22, -46, -44, -30, -15, -27,
		1, 7, -8, -64, -43, -16, 9, 8,
		-15, 36, 12, -54, 8, -28, 24, 14,
	},
}

var egPST = [6][64]int{
	{
		0, 0, 0, 0, 0, 0, 0, 0,
		178, 173, 158, 134, 147, 132, 165, 187,
		94, 100, 85, 67, 56, 53, 82, 84,
		32, 24, 13, 5, -2, 4, 17, 17,
		13, 9, -3, -7, -7, -8, 3, -1,
		4, 7, -6, 1, 0, -5, -1, -8,
		13, 8, 8, 10, 13, 0, 2, -7,
		0, 0, 0, 0, 0, 0, 0, 0,
	},
	{
		-58, -38, -13, -28, -31, -27, -63, -99,
		-25, -8, -25, -2, -9, -25, -24, -52,
		-24, -20, 10, 9, -1, -9, -19, -41,
		-17, 3, 22, 22, 22, 11, 8, -18,
		-18, -6, 16, 25, 16, 17, 4, -18,
		-23, -3, -1, 15, 10, -3, -20, -22,
		-42, -20, -10, -5, -2, -20, -23, -44,
		-29, -51, -23, -15, -22, -18, -50, -64,
	},
	{
		-14, -21, -11, -8, -7, -9, -17, -24,
		-8, -4, 7, -12, -3, -13, -4, -14,
		2, -8, 0, -1, -2, 6, 0, 4,
		-3, 9, 12, 9, 14, 10, 3, 2,
		-6, 3, 13, 19, 7, 10, -3, -9,
		-12, -3, 8, 10, 13, 3, -7, -15,
		-14, -18, -7, -1, 4, -9, -15, -27,
		-23, -9, -23, -5, -9, -16, -5, -17,
	},
	{
		13, 10, 18, 15, 12, 12, 8, 5,
		11, 13, 13, 11, -3, 3, 8, 3,
		7, 7, 7, 5, 4, -3, -5, -3,
		4, 3, 13, 1, 2, 1, -1, 2,
		3, 5, 8, 4, -5, -6, -8, -11,
		-4, 0, -5, -1, -7, -12, -8, -16,
		-6, -6, 0, 2, -9, -9, -11, -3,
		-9, 2, 3, -1, -5, -13, 4, -20,
	},
	{
		-9, 22, 22, 27, 27, 19, 10, 20,
		-17, 20, 32, 41, 58, 25, 30, 0,
		-20, 6, 9, 49, 47, 35, 19, 9,
		3, 22, 24, 45, 57, 40, 57, 36,
		-18, 28, 19, 47, 31, 34, 39, 23,
		-16, -27, 15, 6, 9, 17, 10, 5,
		-22, -23, -30, -16, -16, -23, -36, -32,
		-33, -28, -22, -43, -5, -32, -20, -41,
	},
	{
		-74, -35, -18, -18, -11, 15, 4, -17,
		-12, 17, 14, 17, 17, 38, 23, 11,
		10, 17, 23, 15, 20, 45, 44, 13,
		-8, 22, 24, 27, 26, 33, 26, 3,
		-18, -4, 21, 24, 27, 23, 9, -11,
		-19, -3, 11, 21, 23, 16, 7, -9,
		-27, -11, 4, 13, 14, 4, -5, -17,
		-53, -34, -21, -11, -28, -14, -24, -43,
	},
}

// ponytail: hand-picked weights, untuned; tune with self-play (Texel) when strength matters.
var (
	doubledMg, doubledEg   = 10, 20
	isolatedMg, isolatedEg = 10, 15
	passedMg               = [8]int{0, 5, 5, 10, 20, 35, 60, 0} // by rank from the pawn's side
	passedEg               = [8]int{0, 10, 15, 25, 45, 75, 120, 0}
	mobMg                  = [6]int{0, 4, 5, 2, 1, 0} // per reachable square
	mobEg                  = [6]int{0, 4, 5, 4, 2, 0}
	mobBase                = [6]int{0, 4, 6, 7, 13, 0} // typical count, so mobility centres on 0
	attackWeight           = [6]int{0, 2, 2, 3, 5, 0}  // per king-zone square hit
	shieldBonus            = 12
	bishopPairMg           = 30
	bishopPairEg           = 50
)

const (
	fileA uint64 = 0x0101010101010101
	fileH        = fileA << 7
)

var (
	adjFiles [8]uint64     // the files next to f
	ahead    [2][64]uint64 // squares in front of sq on its file and the adjacent ones
	shield   [2][64]uint64 // the two ranks in front of a king on sq, three files wide
)

func init() {
	for f := 0; f < 8; f++ {
		if f > 0 {
			adjFiles[f] |= fileA << (f - 1)
		}
		if f < 7 {
			adjFiles[f] |= fileA << (f + 1)
		}
	}
	for sq := 0; sq < 64; sq++ {
		f, r := sq&7, sq>>3
		span := adjFiles[f] | fileA<<f
		for rr := 0; rr < 8; rr++ {
			row := span & (0xFF << (rr * 8))
			if rr > r {
				ahead[engine.White][sq] |= row
			} else if rr < r {
				ahead[engine.Black][sq] |= row
			}
			if rr == r+1 || rr == r+2 {
				shield[engine.White][sq] |= row
			}
			if rr == r-1 || rr == r-2 {
				shield[engine.Black][sq] |= row
			}
		}
	}
}

// relSq maps sq to its table index (tables list a8 first) for colour c.
func relSq(c engine.Color, sq int) int {
	if c == engine.White {
		return sq ^ 56
	}
	return sq
}

func pawnAttacks(c engine.Color, b uint64) uint64 {
	if c == engine.White {
		return (b&^fileA)<<7 | (b&^fileH)<<9
	}
	return (b&^fileA)>>9 | (b&^fileH)>>7
}

// pawnStructure scores the doubled, isolated and passed pawns of colour c.
// ponytail: recomputed every node; a pawn hash table is the upgrade.
func pawnStructure(p *engine.Position, c engine.Color) (mg, eg int) {
	own, enemy := p.Bitboard(c, engine.Pawn), p.Bitboard(c^1, engine.Pawn)
	for f := 0; f < 8; f++ {
		n := bits.OnesCount64(own & (fileA << f))
		if n == 0 {
			continue
		}
		mg -= (n - 1) * doubledMg
		eg -= (n - 1) * doubledEg
		if own&adjFiles[f] == 0 {
			mg -= n * isolatedMg
			eg -= n * isolatedEg
		}
	}
	for b := own; b != 0; b &= b - 1 {
		sq := bits.TrailingZeros64(b)
		if ahead[c][sq]&enemy != 0 || ahead[c][sq]&own&(fileA<<(sq&7)) != 0 {
			continue // an enemy pawn can stop it, or it is not the front pawn of its file
		}
		r := sq >> 3
		if c == engine.Black {
			r = 7 - r
		}
		mg += passedMg[r]
		eg += passedEg[r]
	}
	return mg, eg
}

// activity scores the mobility of colour c (squares not held by its own
// pieces or attacked by enemy pawns) and counts attack units on the enemy king zone.
func activity(p *engine.Position, c engine.Color) (mg, eg, kingUnits int) {
	occ := p.Occupied()
	area := ^p.Pieces(c) &^ pawnAttacks(c^1, p.Bitboard(c^1, engine.Pawn))
	ek := bits.TrailingZeros64(p.Bitboard(c^1, engine.King))
	zone := engine.KingAttacks(ek) | 1<<ek
	for pc := engine.Knight; pc <= engine.Queen; pc++ {
		for b := p.Bitboard(c, pc); b != 0; b &= b - 1 {
			sq := bits.TrailingZeros64(b)
			var a uint64
			switch pc {
			case engine.Knight:
				a = engine.KnightAttacks(sq)
			case engine.Bishop:
				a = engine.BishopAttacks(sq, occ)
			case engine.Rook:
				a = engine.RookAttacks(sq, occ)
			case engine.Queen:
				a = engine.BishopAttacks(sq, occ) | engine.RookAttacks(sq, occ)
			}
			n := bits.OnesCount64(a&area) - mobBase[pc]
			mg += n * mobMg[pc]
			eg += n * mobEg[pc]
			kingUnits += attackWeight[pc] * bits.OnesCount64(a&zone)
		}
	}
	return mg, eg, kingUnits
}

// kingShield rewards the pawns of colour c standing just in front of its king.
func kingShield(p *engine.Position, c engine.Color) int {
	k := bits.TrailingZeros64(p.Bitboard(c, engine.King))
	return shieldBonus * bits.OnesCount64(shield[c][k]&p.Bitboard(c, engine.Pawn))
}

// kingDanger grows with the square of the attack, so one stray attacker
// barely counts but a coordinated attack weighs heavily.
func kingDanger(units int) int { return min(units*units/4, 500) }

func bishopPair(p *engine.Position, c engine.Color) (mg, eg int) {
	if bits.OnesCount64(p.Bitboard(c, engine.Bishop)) >= 2 {
		return bishopPairMg, bishopPairEg
	}
	return 0, 0
}

// Evaluate scores p in centipawns from the side to move's point of view.
func Evaluate(p *engine.Position) int {
	var mg, eg [2]int
	phase := 0
	for c := engine.White; c <= engine.Black; c++ {
		for pc := engine.Pawn; pc <= engine.King; pc++ {
			for b := p.Bitboard(c, pc); b != 0; b &= b - 1 {
				sq := relSq(c, bits.TrailingZeros64(b))
				mg[c] += mgValue[pc] + mgPST[pc][sq]
				eg[c] += egValue[pc] + egPST[pc][sq]
				phase += phaseInc[pc]
			}
		}
		pm, pe := pawnStructure(p, c)
		am, ae, units := activity(p, c)
		bm, be := bishopPair(p, c)
		mg[c] += pm + am + bm + kingShield(p, c)
		eg[c] += pe + ae + be
		mg[c^1] -= kingDanger(units)
	}
	phase = min(phase, maxPhase)
	c := p.Side()
	return ((mg[c]-mg[c^1])*phase + (eg[c]-eg[c^1])*(maxPhase-phase)) / maxPhase
}
