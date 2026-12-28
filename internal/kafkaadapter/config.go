package kafkaadapter

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/segmentio/kafka-go"
	"github.com/segmentio/kafka-go/sasl"
	"github.com/segmentio/kafka-go/sasl/plain"
	"github.com/segmentio/kafka-go/sasl/scram"
)

type Config struct {
	Mode        string
	Brokers     []string
	Topic       string
	DLQTopic    string
	GroupID     string
	APIURL      string
	APIKey      string
	PostgresDSN string
	TLSCAFile   string
	TLSEnabled  bool
	SASLUser    string
	SASLPass    string
	SASLMode    string
}

func ConfigFromEnv() (Config, error) {
	c := Config{
		Mode:        os.Getenv("KAFKA_ADAPTER_MODE"),
		Brokers:     strings.Split(os.Getenv("KAFKA_BROKERS"), ","),
		Topic:       os.Getenv("KAFKA_TOPIC"),
		DLQTopic:    os.Getenv("KAFKA_DLQ_TOPIC"),
		GroupID:     os.Getenv("KAFKA_GROUP_ID"),
		APIURL:      os.Getenv("TASK_QUEUE_URL"),
		APIKey:      os.Getenv("TASK_QUEUE_API_KEY"),
		PostgresDSN: os.Getenv("POSTGRES_CONN_STR"),
		TLSCAFile:   os.Getenv("KAFKA_TLS_CA_FILE"),
		SASLUser:    os.Getenv("KAFKA_SASL_USERNAME"),
		SASLPass:    os.Getenv("KAFKA_SASL_PASSWORD"),
		SASLMode:    os.Getenv("KAFKA_SASL_MECHANISM"),
	}
	if raw := os.Getenv("KAFKA_TLS_ENABLED"); raw != "" {
		var err error
		c.TLSEnabled, err = strconv.ParseBool(raw)
		if err != nil {
			return c, fmt.Errorf("KAFKA_TLS_ENABLED must be true or false")
		}
	}
	if c.TLSCAFile != "" {
		c.TLSEnabled = true
	}
	if c.Mode != "inbound" && c.Mode != "outbound" {
		return c, fmt.Errorf("KAFKA_ADAPTER_MODE must be inbound or outbound")
	}
	if c.Topic == "" || len(c.Brokers) == 0 || c.Brokers[0] == "" {
		return c, fmt.Errorf("KAFKA_TOPIC and KAFKA_BROKERS are required")
	}
	for i := range c.Brokers {
		c.Brokers[i] = strings.TrimSpace(c.Brokers[i])
		if c.Brokers[i] == "" {
			return c, fmt.Errorf("KAFKA_BROKERS contains an empty address")
		}
	}
	if c.Mode == "inbound" && (c.GroupID == "" || c.DLQTopic == "" || c.APIURL == "" || c.APIKey == "") {
		return c, fmt.Errorf("inbound mode requires KAFKA_GROUP_ID, KAFKA_DLQ_TOPIC, TASK_QUEUE_URL and TASK_QUEUE_API_KEY")
	}
	if c.Mode == "inbound" && c.DLQTopic == c.Topic {
		return c, fmt.Errorf("KAFKA_DLQ_TOPIC must differ from KAFKA_TOPIC")
	}
	if c.Mode == "outbound" && c.PostgresDSN == "" {
		return c, fmt.Errorf("outbound mode requires POSTGRES_CONN_STR")
	}
	if (c.SASLUser == "") != (c.SASLPass == "") {
		return c, fmt.Errorf("both KAFKA_SASL_USERNAME and KAFKA_SASL_PASSWORD are required")
	}
	return c, nil
}

func (c Config) kafkaSecurity() (*tls.Config, sasl.Mechanism, error) {
	var tlsConfig *tls.Config
	if c.TLSEnabled {
		tlsConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	if c.TLSCAFile != "" {
		pem, err := os.ReadFile(c.TLSCAFile)
		if err != nil {
			return nil, nil, err
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(pem) {
			return nil, nil, fmt.Errorf("KAFKA_TLS_CA_FILE has no usable certificates")
		}
		tlsConfig.RootCAs = roots
	}
	if c.SASLUser == "" {
		return tlsConfig, nil, nil
	}
	if tlsConfig == nil {
		return nil, nil, fmt.Errorf("SASL credentials require KAFKA_TLS_ENABLED=true")
	}
	switch c.SASLMode {
	case "", "scram-sha-512":
		mechanism, err := scram.Mechanism(scram.SHA512, c.SASLUser, c.SASLPass)
		return tlsConfig, mechanism, err
	case "scram-sha-256":
		mechanism, err := scram.Mechanism(scram.SHA256, c.SASLUser, c.SASLPass)
		return tlsConfig, mechanism, err
	case "plain":
		return tlsConfig, plain.Mechanism{Username: c.SASLUser, Password: c.SASLPass}, nil
	default:
		return nil, nil, fmt.Errorf("unsupported KAFKA_SASL_MECHANISM")
	}
}

func (c Config) reader() (*kafka.Reader, error) {
	tlsConfig, mechanism, err := c.kafkaSecurity()
	if err != nil {
		return nil, err
	}
	return kafka.NewReader(kafka.ReaderConfig{
		Brokers: c.Brokers, Topic: c.Topic, GroupID: c.GroupID,
		Dialer:   &kafka.Dialer{Timeout: 10 * time.Second, TLS: tlsConfig, SASLMechanism: mechanism},
		MinBytes: 1, MaxBytes: 2 << 20, CommitInterval: 0,
	}), nil
}

func (c Config) writer(topic string) (*kafka.Writer, error) {
	tlsConfig, mechanism, err := c.kafkaSecurity()
	if err != nil {
		return nil, err
	}
	return &kafka.Writer{
		Addr: kafka.TCP(c.Brokers...), Topic: topic,
		Balancer: &kafka.Hash{}, RequiredAcks: kafka.RequireAll,
		Transport: &kafka.Transport{TLS: tlsConfig, SASL: mechanism, DialTimeout: 10 * time.Second},
		BatchSize: 100, BatchTimeout: 100 * time.Millisecond,
	}, nil
}
