package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"math/rand"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Configuration
type Config struct {
	lock sync.RWMutex

	IngressMode bool
	Port        string
	TargetURL   string
	ErrorRates  map[int]float64 // status code -> error rate (0.0-1.0)
}

func ConfigFromEnvironment() Config {
	proxyURL := getEnvOrDefault("PROXY_URL", "")
	targetURL := getEnvOrDefault("OLLAMA_URL", "http://ollama.ollama")

	ingressMode := false
	if proxyURL != "" {
		ingressMode = true

		if !strings.HasPrefix(proxyURL, "http://") && !strings.HasPrefix(proxyURL, "https://") {
			proxyURL = "http://" + proxyURL
		}

		targetURL = proxyURL
	}

	return Config{
		IngressMode: ingressMode,
		Port:        getEnvOrDefault("PORT", "8080"),
		TargetURL:   targetURL,
		ErrorRates:  make(map[int]float64),
	}
}

// Shared HTTP clients for better concurrency performance
var (
	standardClient *http.Client
	longClient     *http.Client
)

// SetErrorRate sets the error rate for a specific status code (rate is 0.0-1.0)
func (config *Config) SetErrorRate(statusCode int, rate float64) {
	config.lock.Lock()
	defer config.lock.Unlock()

	if rate <= 0 {
		log.Printf("Clearing error injection of status code %d", statusCode)
		delete(config.ErrorRates, statusCode)
	} else {
		log.Printf("Setting error injection: status code %d at rate %.2f%%", statusCode, rate*100)
		config.ErrorRates[statusCode] = rate
	}
}

// ErrorRates represents the JSON structure for setting error rates
type ErrorRates struct {
	Rates map[string]float64 `json:"rates"` // status code as string -> error rate (0.0-100.0)
}

// GetErrorRates returns a copy of current error rates
func (config *Config) GetErrorRates() map[int]float64 {
	config.lock.RLock()
	defer config.lock.RUnlock()

	result := make(map[int]float64)
	for k, v := range config.ErrorRates {
		result[k] = v
	}
	return result
}

// ShouldReturnError determines if an error should be returned and which status code
func (config *Config) ShouldReturnError() (bool, int) {
	config.lock.RLock()
	defer config.lock.RUnlock()

	if len(config.ErrorRates) == 0 {
		return false, 0
	}

	random := rand.Float64()
	cumulative := 0.0

	for status, rate := range config.ErrorRates {
		cumulative += rate
		if random < cumulative {
			log.Printf("Error injection triggered (%.2f < %.2f): returning status %d", random, cumulative, status)
			return true, status
		}
		random -= rate
	}

	// If we reach here, no error is returned
	return false, 0
}

func init() {
	// Initialize shared HTTP clients with connection pooling
	transport := &http.Transport{
		MaxIdleConns:        100,              // Maximum idle connections
		MaxIdleConnsPerHost: 10,               // Maximum idle connections per host
		IdleConnTimeout:     90 * time.Second, // How long idle connections are kept
		DisableKeepAlives:   false,            // Enable keep-alive
	}

	// Standard client for most operations (2 minute timeout)
	standardClient = &http.Client{
		Transport: transport,
		Timeout:   2 * time.Minute,
	}

	// Long client for pull operations (10 minute timeout)
	longClient = &http.Client{
		Transport: transport,
		Timeout:   10 * time.Minute,
	}
}

// OpenAI API structures
type OpenAIRequest struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Stream   bool      `json:"stream"`
}

type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type OpenAIResponse struct {
	ID      string   `json:"id"`
	Object  string   `json:"object"`
	Created int64    `json:"created"`
	Model   string   `json:"model"`
	Choices []Choice `json:"choices"`
	Usage   Usage    `json:"usage"`
}

type Choice struct {
	Index        int     `json:"index"`
	Message      Message `json:"message"`
	FinishReason string  `json:"finish_reason"`
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

// OpenAI Error structures
type OpenAIError struct {
	Error ErrorDetails `json:"error"`
}

type ErrorDetails struct {
	Message string      `json:"message"`
	Type    string      `json:"type"`
	Param   interface{} `json:"param"`
	Code    string      `json:"code"`
}

func main() {
	config := ConfigFromEnvironment()

	// Set Gin mode
	if os.Getenv("GIN_MODE") == "" {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.Default()

	if config.IngressMode {
		log.Printf("Running in Ingress Mode: forwarding all requests to %s", config.TargetURL)
		// Ingress mode: forward all requests to the target URL
		r.Any("/*proxyPath", func(c *gin.Context) {
			// If it's a health or readiness check, handle it directly
			proxyPath := c.Param("proxyPath")
			if c.Request.Method == "GET" && (proxyPath == "/health" || proxyPath == "/ready") {
				switch proxyPath {
				case "/health":
					c.JSON(http.StatusOK, gin.H{"status": "ok"})
					return
				case "/ready":
					c.JSON(http.StatusOK, gin.H{"status": "ready"})
					return
				}
			}

			// Construct the target URL
			target := strings.TrimSuffix(config.TargetURL, "/") + c.Request.RequestURI

			// Create a new request
			req, err := http.NewRequest(c.Request.Method, target, c.Request.Body)
			if err != nil {
				log.Printf("Error creating request: %v", err)
				c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
				return
			}

			// Copy headers
			for key, values := range c.Request.Header {
				for _, value := range values {
					req.Header.Add(key, value)
				}
			}

			// Make the request
			resp, err := standardClient.Do(req)
			if err != nil {
				log.Printf("Error forwarding request: %v", err)
				c.JSON(http.StatusBadGateway, gin.H{"error": "Failed to reach target service"})
				return
			}
			defer resp.Body.Close()

			// Copy response headers
			for key, values := range resp.Header {
				for _, value := range values {
					c.Header(key, value)
				}
			}

			// Set status code and copy body
			c.Status(resp.StatusCode)
			io.Copy(c.Writer, resp.Body)
		})

		// Start the server in ingress mode
		log.Printf("Starting AI ingress-mode proxy on port %s", config.Port)
		if err := r.Run(":" + config.Port); err != nil {
			log.Fatal("Failed to start server:", err)
		}
		return
	}

	// We're not in ingress mode. Deal with individual endpoints.

	// Health check endpoint
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	// Readiness probe endpoint
	r.GET("/ready", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})

	// Error rate configuration endpoint
	r.POST("/api/error", handleErrorConfig(&config))
	r.GET("/api/error", handleGetErrorConfig(&config))

	// Main proxy endpoint
	r.POST("/gen/:model", handleGeneration(&config))

	// OpenAI-compatible endpoint
	r.POST("/v1/chat/completions", handleChatCompletions(&config))

	// Ollama-specific endpoints
	r.GET("/api/tags", handleTags(&config))
	r.POST("/api/pull", handlePull(&config))

	log.Printf("Starting AI proxy server on port %s", config.Port)
	log.Printf("Proxying to: %s", config.TargetURL)

	if err := r.Run(":" + config.Port); err != nil {
		log.Fatal("Failed to start server:", err)
	}
}

func getEnvOrDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

func handleErrorConfig(config *Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		log.Printf("Request starting: POST /api/error from %s", c.ClientIP())

		var req ErrorRates
		if err := c.ShouldBindJSON(&req); err != nil {
			log.Printf("Request completed: POST /api/error - 400 Bad Request (invalid JSON)")
			c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid JSON format"})
			return
		}

		// Convert string status codes to integers and percentages to fractions
		for statusStr, rate := range req.Rates {
			// Parse status code
			var statusCode int
			if _, err := fmt.Sscanf(statusStr, "%d", &statusCode); err != nil {
				log.Printf("Request completed: POST /api/error - 400 Bad Request (invalid status code: %s)", statusStr)
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Invalid status code: %s", statusStr)})
				return
			}

			// Validate status code range
			if statusCode < 100 || statusCode >= 600 {
				log.Printf("Request completed: POST /api/error - 400 Bad Request (status code out of range: %d)", statusCode)
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Status code %d out of valid range (100-599)", statusCode)})
				return
			}

			// Validate rate range (0-100%)
			if rate < 0 || rate > 100 {
				log.Printf("Request completed: POST /api/error - 400 Bad Request (rate out of range: %f)", rate)
				c.JSON(http.StatusBadRequest, gin.H{"error": fmt.Sprintf("Error rate %.2f out of valid range (0-100)", rate)})
				return
			}

			// Convert percentage to fraction and set
			config.SetErrorRate(statusCode, rate/100.0)
		}

		log.Printf("Request completed: POST /api/error - 200 OK")
		c.JSON(http.StatusOK, gin.H{"message": "Error rates updated successfully"})
	}
}

func handleGetErrorConfig(config *Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		log.Printf("Request starting: GET /api/error from %s", c.ClientIP())

		rates := config.GetErrorRates()

		// Convert back to percentage format with string keys
		result := make(map[string]float64)
		for status, rate := range rates {
			result[fmt.Sprintf("%d", status)] = rate * 100.0
		}

		log.Printf("Request completed: GET /api/error - 200 OK")
		c.JSON(http.StatusOK, gin.H{"rates": result})
	}
}

func handleGeneration(config *Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		log.Printf("Request starting: POST /api/%s/gen from %s", c.Param("model"), c.ClientIP())

		model := c.Param("model")
		if model == "" {
			log.Printf("Request completed: POST /api/%s/gen - 400 Bad Request (missing model)", c.Param("model"))
			c.JSON(http.StatusBadRequest, gin.H{"error": "model parameter is required"})
			return
		}

		// Read the request body
		body, err := io.ReadAll(c.Request.Body)
		if err != nil {
			log.Printf("Request completed: POST /api/%s/gen - 400 Bad Request (failed to read body)", model)
			c.JSON(http.StatusBadRequest, gin.H{"error": "failed to read request body"})
			return
		}

		prompt := strings.TrimSpace(string(body))
		if prompt == "" {
			log.Printf("Request completed: POST /api/%s/gen - 400 Bad Request (empty body)", model)
			c.JSON(http.StatusBadRequest, gin.H{"error": "request body cannot be empty"})
			return
		}

		// Check if we should return an error
		if shouldError, statusCode := config.ShouldReturnError(); shouldError {
			log.Printf("Request completed: POST /api/%s/gen - injected error %d", model, statusCode)
			returnErrorByStatusCode(c, statusCode)
			return
		}

		// Forward request to Ollama
		response, err := forwardToOllama(config.TargetURL, model, prompt)
		if err != nil {
			log.Printf("Error forwarding to Ollama: %v", err)
			log.Printf("Request completed: POST /api/%s/gen - 500 Internal Server Error", model)
			c.JSON(http.StatusInternalServerError, OpenAIError{
				Error: ErrorDetails{
					Message: "Internal server error",
					Type:    "server_error",
					Code:    "internal_error",
				},
			})
			return
		}

		log.Printf("Request completed: POST /api/%s/gen - 200 OK", model)
		c.JSON(http.StatusOK, response)
	}
}

func handleChatCompletions(config *Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		log.Printf("Request starting: POST /v1/chat/completions from %s", c.ClientIP())

		// Parse the OpenAI request
		var openaiReq OpenAIRequest
		if err := c.ShouldBindJSON(&openaiReq); err != nil {
			log.Printf("Request completed: POST /v1/chat/completions - 400 Bad Request (invalid JSON)")
			c.JSON(http.StatusBadRequest, OpenAIError{
				Error: ErrorDetails{
					Message: "Invalid request format",
					Type:    "invalid_request_error",
					Code:    "invalid_request",
				},
			})
			return
		}

		// Validate required fields
		if openaiReq.Model == "" {
			log.Printf("Request completed: POST /v1/chat/completions - 400 Bad Request (missing model)")
			c.JSON(http.StatusBadRequest, OpenAIError{
				Error: ErrorDetails{
					Message: "Model parameter is required",
					Type:    "invalid_request_error",
					Code:    "missing_model",
				},
			})
			return
		}

		if len(openaiReq.Messages) == 0 {
			log.Printf("Request completed: POST /v1/chat/completions - 400 Bad Request (missing messages)")
			c.JSON(http.StatusBadRequest, OpenAIError{
				Error: ErrorDetails{
					Message: "Messages array cannot be empty",
					Type:    "invalid_request_error",
					Code:    "missing_messages",
				},
			})
			return
		}

		// Check if we should return an error
		if shouldError, statusCode := config.ShouldReturnError(); shouldError {
			log.Printf("Request completed: POST /v1/chat/completions - injected error %d", statusCode)
			returnErrorByStatusCode(c, statusCode)
		}

		// Forward the request directly to Ollama
		response, err := forwardChatCompletionToOllama(config.TargetURL, &openaiReq)
		if err != nil {
			log.Printf("Error forwarding to Ollama: %v", err)
			log.Printf("Request completed: POST /v1/chat/completions - 500 Internal Server Error")
			c.JSON(http.StatusInternalServerError, OpenAIError{
				Error: ErrorDetails{
					Message: "Internal server error",
					Type:    "server_error",
					Code:    "internal_error",
				},
			})
			return
		}

		log.Printf("Request completed: POST /v1/chat/completions - 200 OK")
		c.JSON(http.StatusOK, response)
	}
}

func handleTags(config *Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		log.Printf("Request starting: GET /api/tags from %s", c.ClientIP())

		// Forward request to Ollama (no error injection for management endpoints)
		url := strings.TrimSuffix(config.TargetURL, "/") + "/api/tags"
		req, err := http.NewRequest("GET", url, nil)
		if err != nil {
			log.Printf("Error creating request: %v", err)
			log.Printf("Request completed: GET /api/tags - 500 Internal Server Error")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
			return
		}

		resp, err := standardClient.Do(req)
		if err != nil {
			log.Printf("Error forwarding to Ollama: %v", err)
			log.Printf("Request completed: GET /api/tags - 500 Internal Server Error")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
			return
		}
		defer resp.Body.Close()

		// Forward the response directly
		log.Printf("Request completed: GET /api/tags - %d", resp.StatusCode)
		c.Header("Content-Type", resp.Header.Get("Content-Type"))
		c.Status(resp.StatusCode)
		io.Copy(c.Writer, resp.Body)
	}
}

func handlePull(config *Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		log.Printf("Request starting: POST /api/pull from %s", c.ClientIP())

		// Forward request to Ollama with the same body (no error injection for management endpoints)
		url := strings.TrimSuffix(config.TargetURL, "/") + "/api/pull"
		req, err := http.NewRequest("POST", url, c.Request.Body)
		if err != nil {
			log.Printf("Error creating request: %v", err)
			log.Printf("Request completed: POST /api/pull - 500 Internal Server Error")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
			return
		}

		// Copy headers
		req.Header.Set("Content-Type", c.GetHeader("Content-Type"))
		if req.Header.Get("Content-Type") == "" {
			req.Header.Set("Content-Type", "application/json")
		}

		resp, err := longClient.Do(req)
		if err != nil {
			log.Printf("Error forwarding to Ollama: %v", err)
			log.Printf("Request completed: POST /api/pull - 500 Internal Server Error")
			c.JSON(http.StatusInternalServerError, gin.H{"error": "Internal server error"})
			return
		}
		defer resp.Body.Close()

		// Forward the response directly (including streaming)
		log.Printf("Request completed: POST /api/pull - %d", resp.StatusCode)
		c.Header("Content-Type", resp.Header.Get("Content-Type"))
		c.Status(resp.StatusCode)
		io.Copy(c.Writer, resp.Body)
	}
}

func returnErrorByStatusCode(c *gin.Context, statusCode int) {
	switch statusCode {
	case 404:
		c.JSON(http.StatusNotFound, OpenAIError{
			Error: ErrorDetails{
				Message: "Injected proxy error, pretending the model does not exist",
				Type:    "invalid_request_error",
				Param:   nil,
				Code:    "model_not_found",
			},
		})
	case 429:
		c.Header("Retry-After", "60")
		c.JSON(http.StatusTooManyRequests, OpenAIError{
			Error: ErrorDetails{
				Message: "Injected rate limit error, pretending rate limit exceeded.",
				Type:    "rate_limit_error",
				Param:   nil,
				Code:    "rate_limit_exceeded",
			},
		})
	case 500:
		c.JSON(http.StatusInternalServerError, OpenAIError{
			Error: ErrorDetails{
				Message: "Injected internal server error",
				Type:    "server_error",
				Param:   nil,
				Code:    "internal_error",
			},
		})
	case 502:
		c.JSON(http.StatusBadGateway, OpenAIError{
			Error: ErrorDetails{
				Message: "Injected bad gateway error",
				Type:    "server_error",
				Param:   nil,
				Code:    "bad_gateway",
			},
		})
	case 503:
		c.JSON(http.StatusServiceUnavailable, OpenAIError{
			Error: ErrorDetails{
				Message: "Injected service unavailable error",
				Type:    "server_error",
				Param:   nil,
				Code:    "service_unavailable",
			},
		})
	default:
		// For any other status code, return a generic error
		c.JSON(statusCode, OpenAIError{
			Error: ErrorDetails{
				Message: fmt.Sprintf("Injected error with status code %d", statusCode),
				Type:    "server_error",
				Param:   nil,
				Code:    "injected_error",
			},
		})
	}
}

func forwardToOllama(ollamaURL, model, prompt string) (*OpenAIResponse, error) {
	// Prepare OpenAI-compatible request
	openaiReq := OpenAIRequest{
		Model: model,
		Messages: []Message{
			{
				Role:    "user",
				Content: prompt,
			},
		},
		Stream: false,
	}

	reqBody, err := json.Marshal(openaiReq)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	// Make request to Ollama
	url := strings.TrimSuffix(ollamaURL, "/") + "/v1/chat/completions"
	req, err := http.NewRequest("POST", url, bytes.NewBuffer(reqBody))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := standardClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to make request to Ollama: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("Ollama returned status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var openaiResp OpenAIResponse
	if err := json.NewDecoder(resp.Body).Decode(&openaiResp); err != nil {
		return nil, fmt.Errorf("failed to decode Ollama response: %w", err)
	}

	return &openaiResp, nil
}

func forwardChatCompletionToOllama(ollamaURL string, openaiReq *OpenAIRequest) (*OpenAIResponse, error) {
	// Forward the request directly to Ollama with the same format
	reqBody, err := json.Marshal(openaiReq)
	if err != nil {
		return nil, fmt.Errorf("failed to marshal request: %w", err)
	}

	// Make request to Ollama
	url := strings.TrimSuffix(ollamaURL, "/") + "/v1/chat/completions"
	req, err := http.NewRequest("POST", url, bytes.NewBuffer(reqBody))
	if err != nil {
		return nil, fmt.Errorf("failed to create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")

	resp, err := standardClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("failed to make request to Ollama: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("Ollama returned status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var openaiResp OpenAIResponse
	if err := json.NewDecoder(resp.Body).Decode(&openaiResp); err != nil {
		return nil, fmt.Errorf("failed to decode Ollama response: %w", err)
	}

	return &openaiResp, nil
}
