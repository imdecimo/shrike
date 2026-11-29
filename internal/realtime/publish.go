package realtime

// Publisher is a nil-safe facade for services that hold an optional hub.
// A nil *Publisher is valid and drops events.
type Publisher struct {
	hub *Hub
}

func NewPublisher(hub *Hub) *Publisher { return &Publisher{hub: hub} }

func (p *Publisher) Publish(eventID int64, topic string, data any) {
	if p == nil || p.hub == nil || eventID <= 0 || !ValidTopic(topic) {
		return
	}
	p.hub.Publish(eventID, topic, data)
}
