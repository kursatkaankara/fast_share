package core

import "time"

// Status values of a Node.
const (
	StatusIdle      = "idle"
	StatusSearching = "searching"
	StatusConnected = "connected"
)

// Event is sent to the UI layer. It is serialised to JSON for both the
// desktop web UI and the Android app.
type Event struct {
	Type     string        `json:"type"` // state | text | transfer | notice
	State    *StateInfo    `json:"state,omitempty"`
	Text     *TextInfo     `json:"text,omitempty"`
	Transfer *TransferInfo `json:"transfer,omitempty"`
	Notice   *NoticeInfo   `json:"notice,omitempty"`
}

// StateInfo describes the connection state.
type StateInfo struct {
	Status       string    `json:"status"`
	Code         string    `json:"code,omitempty"`
	Role         string    `json:"role,omitempty"` // host (created the code) | join (entered it)
	Detail       string    `json:"detail,omitempty"`
	Reconnecting bool      `json:"reconnecting,omitempty"`
	Peer         *PeerInfo `json:"peer,omitempty"`
	Via          string    `json:"via,omitempty"` // lan | internet | bluetooth
	Remote       string    `json:"remote,omitempty"`
	DeviceName   string    `json:"deviceName"`
	Internet     bool      `json:"internet"`
	// Transport is "network" or "bluetooth".
	Transport string `json:"transport"`
	// Bluetooth is the adapter state in Bluetooth mode (BTOn, BTOff, ...).
	Bluetooth string `json:"bluetooth,omitempty"`
	// BTSupported tells whether this build has Bluetooth support.
	BTSupported bool `json:"btSupported"`
	// Paired lists the devices paired over Bluetooth.
	Paired []PairedInfo `json:"paired"`
}

// TextInfo is a text message sent or received.
type TextInfo struct {
	ID   string `json:"id"`
	Dir  string `json:"dir"` // in | out
	Text string `json:"text"`
	Time int64  `json:"time"`
}

// Transfer statuses.
const (
	TransferActive   = "active"
	TransferDone     = "done"
	TransferFailed   = "failed"
	TransferCanceled = "canceled"
)

// TransferInfo describes the progress of one file transfer.
type TransferInfo struct {
	ID     string  `json:"id"`
	Dir    string  `json:"dir"` // in | out
	Name   string  `json:"name"`
	Rel    string  `json:"rel,omitempty"`
	Size   int64   `json:"size"`
	Done   int64   `json:"done"`
	Speed  float64 `json:"speed"` // bytes per second
	Status string  `json:"status"`
	Error  string  `json:"error,omitempty"`
	Path   string  `json:"path,omitempty"`
	Time   int64   `json:"time"`
}

// NoticeInfo is a short message for the user (errors, hints).
type NoticeInfo struct {
	Level   string `json:"level"` // info | warn | error
	Message string `json:"message"`
}

func nowMillis() int64 { return time.Now().UnixMilli() }

// rate tracks a smoothed transfer speed.
type rate struct {
	lastT     time.Time
	lastBytes int64
	speed     float64
}

func (r *rate) update(total int64) float64 {
	now := time.Now()
	if r.lastT.IsZero() {
		r.lastT, r.lastBytes = now, total
		return 0
	}
	dt := now.Sub(r.lastT).Seconds()
	if dt < 0.2 {
		return r.speed
	}
	inst := float64(total-r.lastBytes) / dt
	if r.speed == 0 {
		r.speed = inst
	} else {
		r.speed = 0.6*r.speed + 0.4*inst
	}
	r.lastT, r.lastBytes = now, total
	return r.speed
}
