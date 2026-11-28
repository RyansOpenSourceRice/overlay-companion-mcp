// Package overlay implements the in-memory annotation state for the Go MCP
// server: overlay elements, the display-ownership gate, and operational modes.
// It mirrors the C# OverlayService / DisplayActorGate / ModeManager trio.
package overlay

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"sync"
	"sync/atomic"
)

// Element is a single annotation drawn on the display.
type Element struct {
	ID        string  `json:"id"`
	X         int     `json:"x"`
	Y         int     `json:"y"`
	Width     int     `json:"width"`
	Height    int     `json:"height"`
	Color     string  `json:"color"`
	Opacity   float64 `json:"opacity"`
	Label     string  `json:"label,omitempty"`
	Template  string  `json:"template,omitempty"`
	Monitor   int     `json:"monitor_index"`
	Actor     string  `json:"actor"`
	Temporary int64   `json:"temporary_ms,omitempty"`
	ClickThru bool    `json:"click_through"`
}

// Actor identifies which agent owns the display canvas.
type Actor string

const (
	ActorExterior Actor = "exterior"
	ActorInterior Actor = "interior"
)

// ParseActor maps the tool argument to an Actor ("exterior" default).
func ParseActor(s string) Actor {
	if s == string(ActorInterior) {
		return ActorInterior
	}
	return ActorExterior
}

// Mode is the operational mode governing which actions are allowed.
type Mode string

const (
	ModePassive   Mode = "passive"
	ModeAssist    Mode = "assist"
	ModeAutopilot Mode = "autopilot"
	ModeComposing Mode = "composing"
)

// Service holds overlay state. Overlays render in the web viewer (browser
// pane), so the server only tracks state and broadcasts changes.
type Service struct {
	mu       sync.RWMutex
	overlays map[string]Element

	activeActor atomic.Value // Actor
	mode        atomic.Value // Mode
}

// NewService returns a Service with the exterior agent owning the display
// and the server in passive (view-only) mode, matching the C# defaults.
func NewService() *Service {
	s := &Service{overlays: make(map[string]Element)}
	s.activeActor.Store(ActorExterior)
	s.mode.Store(ModePassive)
	return s
}

// viewOnly lists the actions allowed in passive mode.
func viewOnly(action string) bool {
	switch action {
	case "take_screenshot", "get_display_info", "get_clipboard", "list_overlays":
		return true
	}
	return false
}

// EnsureAllowed mirrors ModeManager.EnsureAllowed: passive mode blocks
// mutating actions with a self-service recovery hint.
func (s *Service) EnsureAllowed(action string) error {
	if s.mode.Load().(Mode) == ModePassive && !viewOnly(action) {
		return fmt.Errorf("%s is blocked in passive mode (view-only). Switch to assist mode to annotate.", action)
	}
	return nil
}

// SetMode switches the operational mode.
func (s *Service) SetMode(m Mode) { s.mode.Store(m) }

// Mode returns the current operational mode.
func (s *Service) Mode() Mode { return s.mode.Load().(Mode) }

// CanWrite reports whether actor currently owns the display canvas.
func (s *Service) CanWrite(a Actor) bool { return s.activeActor.Load().(Actor) == a }

// ActiveActor returns the current display owner.
func (s *Service) ActiveActor() Actor { return s.activeActor.Load().(Actor) }

// SetActiveActor switches display ownership, releasing the previous owner's
// overlays (annotation, not autopilot: only one agent draws at a time).
func (s *Service) SetActiveActor(a Actor) {
	prev := s.ActiveActor()
	if prev == a {
		return
	}
	s.activeActor.Store(a)
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, el := range s.overlays {
		if Actor(el.Actor) == prev {
			delete(s.overlays, id)
		}
	}
}

// Draw stores an overlay, assigning an id when empty.
func (s *Service) Draw(el Element) Element {
	if el.ID == "" {
		var b [4]byte
		_, _ = rand.Read(b[:])
		el.ID = "ov-" + hex.EncodeToString(b[:])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.overlays[el.ID] = el
	return el
}

// Remove deletes an overlay by id, reporting whether it existed.
func (s *Service) Remove(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.overlays[id]; !ok {
		return false
	}
	delete(s.overlays, id)
	return true
}

// List returns all active overlays.
func (s *Service) List() []Element {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]Element, 0, len(s.overlays))
	for _, el := range s.overlays {
		out = append(out, el)
	}
	return out
}
