package service

// ServiceStatus represents the status of a service.
type ServiceStatus struct {
	Running bool              `json:"running"`
	PID     int               `json:"pid,omitempty"`
	Message string            `json:"message"`
	Details map[string]string `json:"details,omitempty"`
}
