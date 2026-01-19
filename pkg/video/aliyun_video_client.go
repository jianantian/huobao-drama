package video

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type AliyunVideoClient struct {
	BaseURL       string
	APIKey        string
	Model         string
	Endpoint      string
	QueryEndpoint string
	HTTPClient    *http.Client
}

type aliyunVideoOutput struct {
	TaskID     string `json:"task_id"`
	TaskStatus string `json:"task_status"`
	VideoURL   string `json:"video_url"`
	Results    []struct {
		URL      string `json:"url"`
		VideoURL string `json:"video_url"`
		CoverURL string `json:"cover_url"`
	} `json:"results"`
}

type aliyunVideoResponse struct {
	Code      string            `json:"code"`
	Message   string            `json:"message"`
	RequestID string            `json:"request_id"`
	Output    aliyunVideoOutput `json:"output"`
}

func NewAliyunVideoClient(baseURL, apiKey, model, endpoint, queryEndpoint string) *AliyunVideoClient {
	if baseURL == "" {
		baseURL = "https://dashscope.aliyuncs.com"
	}
	if endpoint == "" {
		endpoint = "/api/v1/services/aigc/video-generation/video-synthesis"
	}
	if queryEndpoint == "" {
		queryEndpoint = "/api/v1/tasks/{taskId}"
	}

	return &AliyunVideoClient{
		BaseURL:       baseURL,
		APIKey:        apiKey,
		Model:         model,
		Endpoint:      endpoint,
		QueryEndpoint: queryEndpoint,
		HTTPClient: &http.Client{
			Timeout: 10 * time.Minute,
		},
	}
}

func (c *AliyunVideoClient) GenerateVideo(imageURL, prompt string, opts ...VideoOption) (*VideoResult, error) {
	options := &VideoOptions{
		Duration: 5,
	}
	for _, opt := range opts {
		opt(options)
	}

	model := c.Model
	if options.Model != "" {
		model = options.Model
	}

	input := map[string]interface{}{}
	if prompt != "" {
		input["prompt"] = prompt
	}

	if options.FirstFrameURL != "" {
		input["first_frame_url"] = options.FirstFrameURL
	}
	if options.LastFrameURL != "" {
		input["last_frame_url"] = options.LastFrameURL
	}

	if len(options.ReferenceImageURLs) > 0 {
		if len(options.ReferenceImageURLs) == 1 {
			input["image_url"] = options.ReferenceImageURLs[0]
		} else {
			input["image_urls"] = options.ReferenceImageURLs
		}
	} else if imageURL != "" {
		input["image_url"] = imageURL
	}

	params := map[string]interface{}{}
	if options.Duration > 0 {
		params["duration"] = options.Duration
	}
	if options.FPS > 0 {
		params["fps"] = options.FPS
	}
	if options.Seed > 0 {
		params["seed"] = options.Seed
	}
	if options.Resolution != "" {
		params["size"] = normalizeAliyunVideoSize(options.Resolution)
	} else if options.AspectRatio != "" {
		if size := ratioToAliyunSize(options.AspectRatio); size != "" {
			params["size"] = size
		}
	}

	payload := map[string]interface{}{
		"model": model,
		"input": input,
	}
	if len(params) > 0 {
		payload["parameters"] = params
	}

	jsonData, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequest("POST", c.buildURL(c.Endpoint), bytes.NewBuffer(jsonData))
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

	var result aliyunVideoResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse response: %w, body: %s", err, string(body))
	}

	if result.Code != "" && result.Code != "200" && result.Code != "0" {
		return nil, fmt.Errorf("aliyun error: %s", result.Message)
	}

	videoURL := extractAliyunVideoURL(result.Output)
	if result.Output.TaskID != "" {
		return &VideoResult{
			TaskID:    result.Output.TaskID,
			Status:    result.Output.TaskStatus,
			VideoURL:  videoURL,
			Completed: videoURL != "",
		}, nil
	}

	if videoURL == "" {
		return nil, fmt.Errorf("aliyun video generation returned no url")
	}

	return &VideoResult{
		Status:    "completed",
		VideoURL:  videoURL,
		Completed: true,
	}, nil
}

func (c *AliyunVideoClient) GetTaskStatus(taskID string) (*VideoResult, error) {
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

	var result aliyunVideoResponse
	if err := json.Unmarshal(body, &result); err != nil {
		return nil, fmt.Errorf("parse response: %w", err)
	}

	if result.Code != "" && result.Code != "200" && result.Code != "0" {
		return nil, fmt.Errorf("aliyun error: %s", result.Message)
	}

	videoURL := extractAliyunVideoURL(result.Output)
	completed := isAliyunVideoSuccess(result.Output.TaskStatus)
	if completed && videoURL == "" {
		return nil, fmt.Errorf("aliyun task completed but no video url")
	}

	return &VideoResult{
		TaskID:    taskID,
		Status:    result.Output.TaskStatus,
		VideoURL:  videoURL,
		Completed: completed,
	}, nil
}

func (c *AliyunVideoClient) buildURL(endpoint string) string {
	if strings.HasPrefix(endpoint, "http://") || strings.HasPrefix(endpoint, "https://") {
		return endpoint
	}
	if strings.HasPrefix(endpoint, "/") {
		return c.BaseURL + endpoint
	}
	return c.BaseURL + "/" + endpoint
}

func (c *AliyunVideoClient) resolveQueryEndpoint(taskID string) string {
	endpoint := c.QueryEndpoint
	if endpoint == "" {
		endpoint = "/api/v1/tasks/{taskId}"
	}
	return strings.ReplaceAll(endpoint, "{taskId}", taskID)
}

func normalizeAliyunVideoSize(size string) string {
	if size == "" {
		return ""
	}
	size = strings.TrimSpace(size)
	size = strings.ReplaceAll(size, "x", "*")
	size = strings.ReplaceAll(size, "X", "*")
	return size
}

func ratioToAliyunSize(ratio string) string {
	switch ratio {
	case "16:9":
		return "1280*720"
	case "9:16":
		return "720*1280"
	case "1:1":
		return "1024*1024"
	case "4:3":
		return "1024*768"
	default:
		return ""
	}
}

func extractAliyunVideoURL(output aliyunVideoOutput) string {
	if output.VideoURL != "" {
		return output.VideoURL
	}
	for _, r := range output.Results {
		if r.VideoURL != "" {
			return r.VideoURL
		}
		if r.URL != "" {
			return r.URL
		}
	}
	return ""
}

func isAliyunVideoSuccess(status string) bool {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case "SUCCEEDED", "SUCCESS", "COMPLETED":
		return true
	default:
		return false
	}
}
