package domain

// ServerPresence is the players-online snapshot tmServer reports through
// dbServer and web-api serves to the portal (wyd-plataforma #40).
type ServerPresence struct {
	Online        int32
	PeakToday     int32
	UpdatedAtUnix int64 // 0 when tmServer never reported
}
