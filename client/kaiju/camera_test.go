package main

import (
	"math"
	"testing"
)

func near(a, b float32) bool { return math.Abs(float64(a-b)) < 0.01 }

func TestOrbitDefaultIsTheOldFixedCamera(t *testing.T) {
	x, y, z := NewOrbit().Eye()
	if !near(x, 0) || !near(y, 9) || !near(z, 9) {
		t.Fatalf("default eye %v %v %v, want 0 9 9", x, y, z)
	}
}

func TestOrbitDragTurnsAroundTheBoard(t *testing.T) {
	o := NewOrbit()
	o.Drag(300, 0) // a quarter turn sideways
	x, _, z := o.Eye()
	if x <= 5 || !near(z, OrbitTarget[2]) {
		t.Fatalf("after a quarter turn the eye is at x=%v z=%v", x, z)
	}
}

func TestOrbitStaysAboveTheBoard(t *testing.T) {
	o := NewOrbit()
	o.Drag(0, 10000)
	if _, y, _ := o.Eye(); y <= 1 {
		t.Fatalf("dragged under the board: y=%v", y)
	}
	o.Drag(0, -10000)
	x, y, z := o.Eye()
	if y <= 0 || math.Hypot(float64(x), float64(z-OrbitTarget[2])) < 0.5 {
		t.Fatalf("straight overhead flips the view: %v %v %v", x, y, z)
	}
}

func TestOrbitZoomIsClamped(t *testing.T) {
	o := NewOrbit()
	for range 100 {
		o.Zoom(1)
	}
	if o.Dist < 5 {
		t.Fatalf("zoomed into the board: %v", o.Dist)
	}
	for range 100 {
		o.Zoom(-1)
	}
	if o.Dist > 30 {
		t.Fatalf("zoomed out too far: %v", o.Dist)
	}
}
