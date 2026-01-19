package image

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type AliyunImageClient struct {
	BaseURL       string
	APIKey        string
	Model         string
	TextEndpoint  string
	EditEndpoint  string
	QueryEndpoint string
	HTTPClient    *http.Client
}

type aliyunImageOutput struct {
	TaskID     string `json:"task_id"`
	TaskStatus string `json:"task_status"`
	ImageURL   string `json:"image_url"`
	Results    []struct {
		URL      string `json:"url"`
		ImageURL string `json:"image_url"`
	} `json:"results"`
}

type aliyunImageResponse struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	RequestID string            `json:"request_id"`
	Output    aliyunImageOutput `json:"output"`
}

func NewAliyunImageClient(baseURL, apiKey, model, endpoint, queryEndpoint string) *AliyunImageClient {
	if baseURL == "" {
		baseURL = "https://dashscope.aliyuncs.com"
	}
	if endpoint == "" {
		endpoint = "/api/v1/services/aigc/text2image/image-synthesis"
	}
	if queryEndpoint == "" {
		queryEndpoint = "/api/v1/tasks/{taskId}"
	}

	return &AliyunImageClient{
		BaseURL:       baseURL,
		APIKey:        apiKey,
		Model:         model,
		TextEndpoint:  endpoint,
		EditEndpoint:  "/api/v1/services/aigc/multimodal-generation/generation",
		QueryEndpoint: queryEndpoint,
		HTTPClient: &http.Client{
			Timeout: 10 * time.Minute,
		},
	}
}

func (c *AliyunImageClient) GenerateImage(prompt string, opts ...ImageOption) (*ImageResult, error) {
	options := &ImageOptions{}
	for _, opt := range opts {
		opt(options)
	}

	model := c.Model
	if options.Model != "" {
		model = options.Model
	}

	endpoint := c.TextEndpoint
	payload := map[string]interface{}{
		"model": model,
	}

	params := map[string]interface{}{
		"n":             1,
		"prompt_extend": true,
		"watermark":     false,
	}

	if options.NegativePrompt != "" {
		params["negative_prompt"] = options.NegativePrompt
	}

	size := normalizeAliyunSize(options.Size)
	if size == "" && options.Width > 0 && options.Height > 0 {
		size = fmt.Sprintf("%d*%d", options.Width, options.Height)
	}
	if size != "" {
		params["size"] = size
	}

	if len(options.ReferenceImages) > 0 {
		endpoint = c.EditEndpoint
		content := make([]interface{}, 0, len(options.ReferenceImages)+1)
		for _, url := range options.ReferenceImages {
			content = append(content, map[string]string{"image": url})
		}
		content = append(content, map[string]string{"text": prompt})
		payload["input"] = map[string]interface{}{
			"messages": []map[string]interface{}{
				{
					"role":    "user",
					"content": content,
				},
			},
		}
	} else {
		payload["input"] = map[string]interface{}{
			"prompt": prompt,
		}
	}

	if len(params) > 0 {
		payload["parameters"] = params
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequest("POST", c.buildURL(endpoint), bytes.NewBuffer(jsonData))
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+c.APIKey)
	req.Header.Set("X-DashScope-Async", "enable")

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusAccepted {
		return nil, fmt.Errorf("API error (status %d): %s", resp.StatusCode, string(body))
	}

	var result aliyunImageResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse response: %w, body: %s", err, string(body))
	}

	if result.Code != "" && result.Code != "200" && result.Code != "0" {
		return nil, fmt.Errorf("aliyun error: %s", result.Message)
	}

	imageURL := extractAliyunImageURL(result.Output)
	if result.Output.TaskID != "" {
		return &ImageResult{
			TaskID:    result.Output.TaskID,
			Status:    result.Output.TaskStatus,
			ImageURL:  imageURL,
			Completed: imageURL != "",
		}, nil
	}

	if imageURL == "" {
		return nil, fmt.Errorf("aliyun image generation returned no url")
	}

	return &ImageResult{
		Status:    "completed",
		ImageURL:  imageURL,
		Completed: true,
	}, nil
}

func (c *AliyunImageClient) GetTaskStatus(taskID string) (*ImageResult, error) {
	req, err := http.NewRequest("GET", c.buildURL(c.resolveQueryEndpoint(taskID)), nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+c.APIKey)

	resp, err := c.HTTPClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("send request: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("read response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API error (status %d): %s", resp.StatusCode, string(body))
	}

	var result aliyunImageResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}

	if result.Code != "" && result.Code != "200" && result.Code != "0" {
		return nil, fmt.Errorf("aliyun error: %s", result.Message)
	}

	imageURL := extractAliyunImageURL(result.Output)
	completed := isAliyunSuccess(result.Output.TaskStatus)
	if completed && imageURL == "" {
		return nil, fmt.Errorf("aliyun task completed but no image url")
	}

	return &ImageResult{
		TaskID:    taskID,
		Status:    result.Output.TaskStatus,
		ImageURL:  imageURL,
		Completed: completed,
	}, nil
}

func (c *AliyunImageClient) buildURL(endpoint string) string {
	if strings.HasPrefix(endpoint, "http://") || strings.HasPrefix(endpoint, "https://") {
		return endpoint
	}
	if strings.HasPrefix(endpoint, "/") {
		return c.BaseURL + endpoint
	}
	return c.BaseURL + "/" + endpoint
}

func (c *AliyunImageClient) resolveQueryEndpoint(taskID string) string {
	endpoint := c.QueryEndpoint
	if endpoint == "" {
		endpoint = "/api/v1/tasks/{taskId}"
	}
	return strings.ReplaceAll(endpoint, "{taskId}", taskID)
}

func normalizeAliyunSize(size string) string {
	if size == "" {
		return ""
	}
	size = strings.TrimSpace(size)
	size = strings.ReplaceAll(size, "x", "*")
	size = strings.ReplaceAll(size, "X", "*")
	return size
}

func extractAliyunImageURL(output aliyunImageOutput) string {
	if output.ImageURL != "" {
		return output.ImageURL
	}
	for _, r := range output.Results {
		if r.URL != "" {
			return r.URL
		}
		if r.ImageURL != "" {
			return r.ImageURL
		}
	}
	return ""
}

func isAliyunSuccess(status string) bool {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "SUCCEEDED", "SUCCESS", "COMPLETED":
		return true
	default:
		return false
	}
}
