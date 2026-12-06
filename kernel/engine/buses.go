package engine

// MaxGroupBuses is the maximum number of user-declared group buses.
const MaxGroupBuses = 8

// GroupBusConfig configures one user-declared group bus.
type GroupBusConfig struct {
	Name    string  `json:",omitempty"`
	GainDB  float64 `json:",omitempty"`
	GainSet bool    `json:",omitempty"`
	Off     bool    `json:",omitempty"`
	// Mute silences the bus and its sends. Unlike Off, no level automation
	// lane can lift it.
	Mute        bool                `json:",omitempty"`
	Pan         float64             `json:",omitempty"`
	OutMaster   bool                `json:",omitempty"`
	OutGroupBus uint8               `json:",omitempty"`
	InsertChain []TrackEffectConfig `json:",omitempty"`
	SendA       float64             `json:",omitempty"`
	SendB       float64             `json:",omitempty"`
	SendAPre    bool                `json:",omitempty"`
	SendBPre    bool                `json:",omitempty"`
	ExtraSends  []SendConfig        `json:",omitempty"`
}
