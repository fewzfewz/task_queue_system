// Command capacity runs the production acceptance load profile against staging.
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type phaseReport struct {
	Rate              int     `json:"target_jobs_per_second"`
	Duration          string  `json:"target_duration"`
	Planned           int     `json:"planned"`
	Accepted          int     `json:"accepted"`
	Errors            int     `json:"errors"`
	ElapsedSeconds    float64 `json:"elapsed_seconds"`
	AcceptedPerSecond float64 `json:"accepted_per_second"`
	LatencyP95MS      float64 `json:"enqueue_p95_ms"`
	LatencyP99MS      float64 `json:"enqueue_p99_ms"`
	Passed            bool    `json:"passed"`
}

type sample struct {
	At              time.Time `json:"at"`
	Pending         int64     `json:"pending"`
	DLQ             int64     `json:"dlq"`
	Outbox          float64   `json:"outbox"`
	WorkerBusyRatio float64   `json:"worker_busy_ratio"`
}

type report struct {
	StartedAt      time.Time   `json:"started_at"`
	FinishedAt     time.Time   `json:"finished_at"`
	Sustained      phaseReport `json:"sustained"`
	Burst          phaseReport `json:"burst"`
	Samples        []sample    `json:"samples"`
	BacklogDrained bool        `json:"backlog_drained"`
	Qualified      bool        `json:"qualified"`
}

func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sort.Float64s(values)
	i := int(float64(len(values)-1) * p)
	return values[i]
}

func runPhase(client *http.Client, baseURL, key string, payload []byte, rate int, duration time.Duration, concurrency int) phaseReport {
	planned := int(duration.Seconds() * float64(rate))
	result := phaseReport{Rate: rate, Duration: duration.String(), Planned: planned}
	jobs := make(chan struct{}, concurrency*2)
	var mu sync.Mutex
	latencies := make([]float64, 0, planned)
	var workers sync.WaitGroup
	start := time.Now()
	for i := 0; i < concurrency; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for range jobs {
				begin := time.Now()
				req, err := http.NewRequest(http.MethodPost, baseURL+"/jobs", bytes.NewReader(payload))
				if err == nil {
					req.Header.Set("Content-Type", "application/json")
					req.Header.Set("X-API-Key", key)
					var response *http.Response
					response, err = client.Do(req)
					if err == nil {
						_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 8192))
						_ = response.Body.Close()
						if response.StatusCode != http.StatusCreated {
							err = fmt.Errorf("HTTP %d", response.StatusCode)
						}
					}
				}
				mu.Lock()
				if err != nil {
					result.Errors++
				} else {
					result.Accepted++
					latencies = append(latencies, float64(time.Since(begin).Microseconds())/1000)
				}
				mu.Unlock()
			}
		}()
	}
	interval := time.Second / time.Duration(rate)
	ticker := time.NewTicker(interval)
	for i := 0; i < planned; i++ {
		<-ticker.C
		jobs <- struct{}{}
	}
	ticker.Stop()
	close(jobs)
	workers.Wait()
	result.ElapsedSeconds = time.Since(start).Seconds()
	result.AcceptedPerSecond = float64(result.Accepted) / result.ElapsedSeconds
	result.LatencyP95MS = percentile(latencies, .95)
	result.LatencyP99MS = percentile(latencies, .99)
	result.Passed = result.Errors == 0 && result.Accepted == planned && result.AcceptedPerSecond >= float64(rate)*.99
	return result
}

func scrape(client *http.Client, url, name string) (float64, error) {
	response, err := client.Get(url)
	if err != nil {
		return 0, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("metrics %s: HTTP %d", url, response.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if err != nil {
		return 0, err
	}
	for _, line := range strings.Split(string(body), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 && fields[0] == name {
			return strconv.ParseFloat(fields[1], 64)
		}
	}
	return 0, fmt.Errorf("metric %s missing from %s", name, url)
}

func readSample(client *http.Client, baseURL, key, schedulerMetrics string, workerMetrics []string) (sample, error) {
	req, err := http.NewRequest(http.MethodGet, baseURL+"/api/v1/stats", nil)
	if err != nil {
		return sample{}, err
	}
	req.Header.Set("X-API-Key", key)
	response, err := client.Do(req)
	if err != nil {
		return sample{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return sample{}, fmt.Errorf("stats: HTTP %d", response.StatusCode)
	}
	var stats struct {
		Pending int64 `json:"total_pending"`
		DLQ     int64 `json:"total_dlq"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&stats); err != nil {
		return sample{}, err
	}
	outbox, err := scrape(client, schedulerMetrics, "task_queue_delivery_outbox_pending")
	if err != nil {
		return sample{}, err
	}
	var busy float64
	for _, url := range workerMetrics {
		value, err := scrape(client, url, "task_queue_worker_busy_ratio")
		if err != nil {
			return sample{}, err
		}
		busy += value
	}
	return sample{At: time.Now().UTC(), Pending: stats.Pending, DLQ: stats.DLQ, Outbox: outbox, WorkerBusyRatio: busy / float64(len(workerMetrics))}, nil
}

func main() {
	baseURL := flag.String("base-url", "", "staging API URL")
	payloadPath := flag.String("payload-file", "", "JSON job request with an idempotent, harmless handler")
	schedulerMetrics := flag.String("scheduler-metrics-url", "", "internal scheduler /metrics URL")
	workerMetricURLs := flag.String("worker-metrics-urls", "", "comma-separated internal worker /metrics URLs")
	sustainedRate := flag.Int("sustained-rate", 1000, "sustained accepted jobs per second target")
	sustainedDuration := flag.Duration("sustained-duration", 30*time.Minute, "sustained phase duration")
	burstRate := flag.Int("burst-rate", 2000, "burst accepted jobs per second target")
	burstDuration := flag.Duration("burst-duration", 5*time.Minute, "burst phase duration")
	settle := flag.Duration("settle", 5*time.Minute, "maximum time for backlog to drain")
	concurrency := flag.Int("concurrency", 256, "parallel HTTP clients")
	output := flag.String("output", "", "JSON report path")
	flag.Parse()
	key := os.Getenv("TASK_QUEUE_API_KEY")
	if *baseURL == "" || *payloadPath == "" || *schedulerMetrics == "" || *workerMetricURLs == "" || key == "" || *sustainedRate <= 0 || *burstRate <= 0 || *concurrency <= 0 || *sustainedDuration <= 0 || *burstDuration <= 0 {
		fmt.Fprintln(os.Stderr, "base-url, payload-file, metrics URLs, TASK_QUEUE_API_KEY, and positive rates/durations/concurrency are required")
		os.Exit(2)
	}
	payload, err := os.ReadFile(*payloadPath)
	if err != nil || !json.Valid(payload) {
		fmt.Fprintln(os.Stderr, "payload-file must contain JSON:", err)
		os.Exit(2)
	}
	urls := strings.Split(*workerMetricURLs, ",")
	for _, url := range urls {
		if strings.TrimSpace(url) == "" {
			fmt.Fprintln(os.Stderr, "empty worker metrics URL")
			os.Exit(2)
		}
	}
	client := &http.Client{Timeout: 20 * time.Second, Transport: &http.Transport{MaxIdleConns: *concurrency, MaxIdleConnsPerHost: *concurrency, MaxConnsPerHost: *concurrency}}
	result := report{StartedAt: time.Now().UTC()}
	var mu sync.Mutex
	var sampleErr error
	collect := func() {
		item, err := readSample(client, strings.TrimRight(*baseURL, "/"), key, *schedulerMetrics, urls)
		mu.Lock()
		defer mu.Unlock()
		if err != nil {
			sampleErr = err
		} else {
			result.Samples = append(result.Samples, item)
		}
	}
	collect()
	if sampleErr != nil {
		fmt.Fprintln(os.Stderr, "initial metrics sample failed:", sampleErr)
		os.Exit(1)
	}
	stop := make(chan struct{})
	var sampler sync.WaitGroup
	sampler.Add(1)
	go func() {
		defer sampler.Done()
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				collect()
			case <-stop:
				return
			}
		}
	}()
	base := strings.TrimRight(*baseURL, "/")
	result.Sustained = runPhase(client, base, key, payload, *sustainedRate, *sustainedDuration, *concurrency)
	result.Burst = runPhase(client, base, key, payload, *burstRate, *burstDuration, *concurrency)
	deadline := time.Now().Add(*settle)
	for time.Now().Before(deadline) {
		collect()
		mu.Lock()
		if len(result.Samples) >= 2 {
			first, last := result.Samples[0], result.Samples[len(result.Samples)-1]
			result.BacklogDrained = last.Pending <= first.Pending && last.Outbox <= first.Outbox && last.DLQ <= first.DLQ
		}
		mu.Unlock()
		if result.BacklogDrained {
			break
		}
		time.Sleep(10 * time.Second)
	}
	close(stop)
	sampler.Wait()
	result.FinishedAt = time.Now().UTC()
	result.Qualified = sampleErr == nil && result.Sustained.Passed && result.Burst.Passed && result.BacklogDrained
	encoded, _ := json.MarshalIndent(result, "", "  ")
	if *output != "" {
		if err := os.WriteFile(*output, append(encoded, '\n'), 0600); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	fmt.Println(string(encoded))
	if sampleErr != nil {
		fmt.Fprintln(os.Stderr, "metrics sample failed:", sampleErr)
	}
	if !result.Qualified {
		os.Exit(1)
	}
}
