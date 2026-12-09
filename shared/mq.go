package shared

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"sync"
	"time"

	amqp "github.com/rabbitmq/amqp091-go"
)

// DialRabbitMQ retries until RabbitMQ accepts connections (it starts slower than the services).
func DialRabbitMQ(url string) (*amqp.Connection, error) {
	var lastErr error
	for attempt := 1; attempt <= 30; attempt++ {
		conn, err := amqp.Dial(url)
		if err == nil {
			return conn, nil
		}
		lastErr = err
		log.Printf("RabbitMQ not ready (attempt %d): %v", attempt, err)
		time.Sleep(2 * time.Second)
	}
	return nil, fmt.Errorf("could not connect to RabbitMQ: %w", lastErr)
}

// ExitOnClose ends the process when a RabbitMQ connection or channel closes
// unexpectedly: the broker restarted, the network dropped, or a channel error
// closed a channel. The services do not reconnect by themselves; Docker
// (restart: unless-stopped) or ECS starts a fresh process, which connects again
// and redelivers any unacknowledged messages. A Close made by the service
// itself, during shutdown, reports nil and is ignored.
func ExitOnClose(what string, closed chan *amqp.Error) {
	go func() {
		if err := <-closed; err != nil {
			log.Fatalf("RabbitMQ %s closed: %v; exiting so the service restarts and reconnects", what, err)
		}
	}()
}

// WatchConnection calls ExitOnClose for the connection, which logs why it
// closed, and for the publish channel, which can close on its own while the
// connection stays up. The consume loops exit when their channel closes.
func WatchConnection(conn *amqp.Connection, p *Publisher) {
	ExitOnClose("connection", conn.NotifyClose(make(chan *amqp.Error, 1)))
	ExitOnClose("publish channel", p.ch.NotifyClose(make(chan *amqp.Error, 1)))
}

// DeclareQueues declares durable work queues that dead-letter rejected messages.
// Both services call it, so startup order does not matter.
func DeclareQueues(ch *amqp.Channel) error {
	if _, err := ch.QueueDeclare(DeadLetterQueue, true, false, false, false, nil); err != nil {
		return fmt.Errorf("declare %s: %w", DeadLetterQueue, err)
	}
	args := amqp.Table{
		"x-dead-letter-exchange":    "",
		"x-dead-letter-routing-key": DeadLetterQueue,
	}
	for _, q := range []string{RequestQueue, ReportQueue, SpotUpdateQueue} {
		if _, err := ch.QueueDeclare(q, true, false, false, false, args); err != nil {
			return fmt.Errorf("declare %s: %w", q, err)
		}
	}
	return nil
}

// Publisher sends persistent JSON messages on a dedicated channel.
type Publisher struct {
	mu sync.Mutex
	ch *amqp.Channel
}

func NewPublisher(conn *amqp.Connection) (*Publisher, error) {
	ch, err := conn.Channel()
	if err != nil {
		return nil, err
	}
	return &Publisher{ch: ch}, nil
}

func (p *Publisher) PublishJSON(ctx context.Context, queue string, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.ch.PublishWithContext(ctx, "", queue, false, false, amqp.Publishing{
		ContentType:  "application/json",
		DeliveryMode: amqp.Persistent,
		Body:         body,
	})
}

// Reject requeues a message once; a second failure sends it to the dead-letter queue.
func Reject(d amqp.Delivery, reason error) {
	if d.Redelivered {
		log.Printf("giving up on message, sending to %s: %v", DeadLetterQueue, reason)
		_ = d.Nack(false, false)
		return
	}
	log.Printf("retrying message once: %v", reason)
	_ = d.Nack(false, true)
}
