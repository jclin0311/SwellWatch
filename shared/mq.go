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
