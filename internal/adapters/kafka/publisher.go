// Package kafka implements ports.EventPublisher using kafka-go.
package kafka

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	kafkago "github.com/segmentio/kafka-go"
	"go.uber.org/zap"

	"github.com/mariosoaresreis/go-ledger-command/internal/domain"
)

const TopicTransactions = "ledger.transactions"

// Publisher writes domain events to the ledger.transactions Kafka topic.
type Publisher struct {
	w   *kafkago.Writer
	log *zap.Logger
}

func New(brokers []string, log *zap.Logger) *Publisher {
	return &Publisher{
		log: log,
		w: &kafkago.Writer{
			Addr:         kafkago.TCP(brokers...),
			Topic:        TopicTransactions,
			Balancer:     &kafkago.Hash{},    // AggregateID → same partition → ordering
			RequiredAcks: kafkago.RequireAll, // wait for all ISR replicas
			Async:        false,
			BatchTimeout: 5 * time.Millisecond,
		},
	}
}

// Publish serialises event to JSON and writes it to Kafka.
// The Kafka message key is the AggregateID so all events for one aggregate
// land on the same partition and are consumed in order.
func (p *Publisher) Publish(ctx context.Context, event domain.Event) error {
	data, err := json.Marshal(event)
	if err != nil {
		return fmt.Errorf("marshal event: %w", err)
	}

	msg := kafkago.Message{
		Key:   []byte(event.AggregateID.String()),
		Value: data,
		Time:  event.OccurredAt,
		Headers: []kafkago.Header{
			{Key: "event-type", Value: []byte(event.Type)},
			{Key: "event-id",   Value: []byte(event.ID.String())},
		},
	}

	if err := p.w.WriteMessages(ctx, msg); err != nil {
		p.log.Error("kafka publish failed",
			zap.String("event_type", string(event.Type)),
			zap.String("aggregate_id", event.AggregateID.String()),
			zap.Error(err),
		)
		return err
	}
	return nil
}

func (p *Publisher) Close() error { return p.w.Close() }
