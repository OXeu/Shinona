package run

const maxPendingSteering = 16

func CheckSteeringAdmission(pending int64) error {
	if pending >= maxPendingSteering {
		return ErrQueueFull
	}
	return nil
}

type SteeringMessage struct {
	ID        string `json:"id,omitempty"`
	Text      string `json:"text"`
	Delivered bool   `json:"delivered"`
}
