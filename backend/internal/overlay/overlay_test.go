package overlay

import "testing"

func TestDrawListRemove(t *testing.T) {
	s := NewService()
	el := s.Draw(Element{X: 1, Y: 2, Width: 10, Height: 10})
	if el.ID == "" {
		t.Fatal("expected assigned id")
	}
	if got := len(s.List()); got != 1 {
		t.Fatalf("expected 1 overlay, got %d", got)
	}
	if !s.Remove(el.ID) {
		t.Fatal("expected remove true")
	}
	if s.Remove(el.ID) {
		t.Fatal("expected remove false on missing id")
	}
}

func TestActorGateReleasesOverlays(t *testing.T) {
	s := NewService() // exterior owns by default
	s.Draw(Element{X: 1, Y: 1, Width: 5, Height: 5, Actor: string(ActorExterior)})
	if !s.CanWrite(ActorExterior) || s.CanWrite(ActorInterior) {
		t.Fatal("exterior should own the display")
	}
	s.SetActiveActor(ActorInterior)
	if got := len(s.List()); got != 0 {
		t.Fatalf("expected previous owner overlays released, got %d", got)
	}
	if !s.CanWrite(ActorInterior) {
		t.Fatal("interior should own the display now")
	}
}

func TestPassiveModeBlocksMutations(t *testing.T) {
	s := NewService()
	if err := s.EnsureAllowed("take_screenshot"); err != nil {
		t.Fatalf("view-only action should pass: %v", err)
	}
	if err := s.EnsureAllowed("draw_overlay"); err == nil {
		t.Fatal("expected passive mode to block draw_overlay")
	}
	s.SetMode(ModeAssist)
	if err := s.EnsureAllowed("draw_overlay"); err != nil {
		t.Fatalf("assist mode should allow: %v", err)
	}
}
