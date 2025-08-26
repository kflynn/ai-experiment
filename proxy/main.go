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
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// Configuration
type Config struct {
	Port         string
	OllamaURL    string
	ErrorRate    float64 // Percentage of requests that should return errors (0-100)
	NotFoundRate float64 // Percentage of errors that should be 404 vs 429
}

// Shared HTTP clients for better concurrency performance
var (
	standardClient *http.Client
	longClient     *http.Client
)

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

	rand.Seed(time.Now().UnixNano())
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
	config := loadConfig()

	// Set Gin mode
	if os.Getenv("GIN_MODE") == "" {
		gin.SetMode(gin.ReleaseMode)
	}

	r := gin.Default()

	// Health check endpoint
	r.GET("/health", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ok"})
	})

	// Readiness probe endpoint
	r.GET("/ready", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"status": "ready"})
	})

	// Main proxy endpoint
	r.POST("/gen/:model", handleGeneration(config))

	// OpenAI-compatible endpoint
	r.POST("/v1/chat/completions", handleChatCompletions(config))

	// Ollama-specific endpoints
	r.GET("/api/tags", handleTags(config))
	r.POST("/api/pull", handlePull(config))

	log.Printf("Starting AI proxy server on port %s", config.Port)
	log.Printf("Proxying to: %s", config.OllamaURL)
	log.Printf("Error rate: %.1f%% (%.1f%% 404, %.1f%% 429)",
		config.ErrorRate,
		config.ErrorRate*config.NotFoundRate/100,
		config.ErrorRate*(100-config.NotFoundRate)/100)

	if err := r.Run(":" + config.Port); err != nil {
		log.Fatal("Failed to start server:", err)
	}
}

func loadConfig() Config {
	config := Config{
		Port:         getEnvOrDefault("PORT", "8080"),
		OllamaURL:    getEnvOrDefault("OLLAMA_URL", "http://ollama.ollama"),
		ErrorRate:    getEnvFloatOrDefault("ERROR_RATE", 10.0),
		NotFoundRate: getEnvFloatOrDefault("NOT_FOUND_RATE", 50.0),
	}

	// Validate error rates
	if config.ErrorRate < 0 || config.ErrorRate > 100 {
		log.Fatal("ERROR_RATE must be between 0 and 100")
	}
	if config.NotFoundRate < 0 || config.NotFoundRate > 100 {
		log.Fatal("NOT_FOUND_RATE must be between 0 and 100")
	}

	return config
}

func getEnvOrDefault(key, defaultValue string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return defaultValue
}

func getEnvFloatOrDefault(key string, defaultValue float64) float64 {
	if value := os.Getenv(key); value != "" {
		if f, err := strconv.ParseFloat(value, 64); err == nil {
			return f
		}
	}
	return defaultValue
}

func handleGeneration(config Config) gin.HandlerFunc {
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
		if shouldReturnError(config.ErrorRate) {
			log.Printf("Request completed: POST /api/%s/gen - injected error", model)
			returnOpenAIError(c, config.NotFoundRate)
			return
		}

		// Forward request to Ollama
		response, err := forwardToOllama(config.OllamaURL, model, prompt)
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

func handleChatCompletions(config Config) gin.HandlerFunc {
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
		if shouldReturnError(config.ErrorRate) {
			log.Printf("Request completed: POST /v1/chat/completions - injected error")
			returnOpenAIError(c, config.NotFoundRate)
			return
		}

		// Forward the request directly to Ollama
		response, err := forwardChatCompletionToOllama(config.OllamaURL, &openaiReq)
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

func handleTags(config Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		log.Printf("Request starting: GET /api/tags from %s", c.ClientIP())

		// Forward request to Ollama (no error injection for management endpoints)
		url := strings.TrimSuffix(config.OllamaURL, "/") + "/api/tags"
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

func handlePull(config Config) gin.HandlerFunc {
	return func(c *gin.Context) {
		log.Printf("Request starting: POST /api/pull from %s", c.ClientIP())

		// Forward request to Ollama with the same body (no error injection for management endpoints)
		url := strings.TrimSuffix(config.OllamaURL, "/") + "/api/pull"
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

func shouldReturnError(errorRate float64) bool {
	return rand.Float64()*100 < errorRate
}

func returnOpenAIError(c *gin.Context, notFoundRate float64) {
	if rand.Float64()*100 < notFoundRate {
		// Return 404 error
		c.JSON(http.StatusNotFound, OpenAIError{
			Error: ErrorDetails{
				Message: "Injected proxy error, pretending the model does not exist",
				Type:    "invalid_request_error",
				Param:   nil,
				Code:    "model_not_found",
			},
		})
	} else {
		// Return 429 rate limit error
		c.Header("Retry-After", "60")
		c.JSON(http.StatusTooManyRequests, OpenAIError{
			Error: ErrorDetails{
				Message: "Injected rate limit error, pretending rate limit exceeded.",
				Type:    "rate_limit_error",
				Param:   nil,
				Code:    "rate_limit_exceeded",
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
