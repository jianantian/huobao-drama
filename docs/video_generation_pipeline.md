# Video Generation Pipeline

This document describes the current video-generation flow, including the async
processing model and provider-specific request/response shapes.

## API Entry Points

- `POST /api/videos` -> `GenerateVideo`
- `POST /api/videos/image/:image_gen_id` -> `GenerateVideoFromImage`
- `POST /api/videos/episode/:episode_id/batch` -> `BatchGenerateForEpisode`
- `GET /api/videos/:id` -> query generation status

## Sequence Diagram (Frontend -> Providers)

```mermaid
sequenceDiagram
  autonumber
  participant UI as Web UI
  participant API as API (Gin)
  participant VGS as VideoGenerationService
  participant DB as DB
  participant AI as AIService
  participant VC as VideoClient
  participant Prov as Provider API
  participant LS as LocalStorage

  UI->>API: POST /videos | /videos/image/:id | /videos/episode/:id/batch
  API->>VGS: GenerateVideo / GenerateVideoFromImage
  VGS->>DB: validate storyboard/image gen; create video_generations (pending)
  VGS-->>API: VideoGeneration record
  VGS->>VGS: async ProcessVideoGeneration(id)
  VGS->>AI: GetConfigForModel or GetDefaultConfig ("video")
  AI->>DB: load ai_service_configs
  AI-->>VGS: provider config
  VGS->>VC: build options + GenerateVideo(imageURL, prompt, opts)
  VC->>Prov: create task or generate video
  Prov-->>VC: task_id or video_url
  VC-->>VGS: VideoResult

  alt task_id returned
    VGS->>DB: update task_id, status=processing
    loop polling (max 300, 10s interval)
      VGS->>VC: GetTaskStatus(task_id)
      VC->>Prov: GET task status
      Prov-->>VC: status, video_url?, error?
      VC-->>VGS: VideoResult
      alt completed with video_url
        VGS->>LS: download video for cache (optional)
        VGS->>DB: status=completed, video_url, duration/size
        VGS->>DB: update storyboard.video_url (if storyboard_id)
      else error/timeout
        VGS->>DB: status=failed, error_msg
      end
    end
  else video_url returned immediately
    VGS->>LS: download video for cache (optional)
    VGS->>DB: status=completed, video_url, duration/size
  end
```

## Pipeline Summary

- `GenerateVideo` validates storyboard + image gen linkage, writes a `video_generations` row,
  then spawns `ProcessVideoGeneration` asynchronously.
- Provider selection comes from AI config (`ai_service_configs`) and is resolved by
  `GetConfigForModel` or `GetDefaultConfig` for service type `video`.
- Reference images are converted to cloud-accessible URLs when possible
  (`resolveCloudURL` uses TOS presigned URLs if the source is local).
- If the provider returns a `task_id`, the service polls every 10 seconds (max 300 attempts)
  until completion, error, or timeout.
- On completion, the service caches the video in local storage and updates the
  `video_generations` row and the storyboard's `video_url`.

## Provider Request/Response Mapping

Note: the concrete provider is controlled by `ai_service_configs.provider`. The
request `provider` field is persisted to the `video_generations` row but client
selection is based on the config provider.

| Provider (config.Provider) | Create request (fields) | Task / poll response fields | Notes |
| --- | --- | --- | --- |
| `chatfire` (doubao/seedance models) | `model`, `content[]` with `text` + `image_url{url}` and optional `role` | `id` or `task_id`, `status`, `data.video_url` or `content.video_url`, `error` | Prompt text appends `--ratio` and `--dur`. Roles: `reference_image`, `first_frame`, `last_frame`. |
| `chatfire` (sora models) | `model`, `prompt`, `seconds`, `size`, `input_reference` | `id` or `task_id`, `status`, `data.video_url`, `error` | `size` mapped from ratio: `16:9` -> `1280x720`, `9:16` -> `720x1280`. |
| `chatfire` (default) | `model`, `prompt`, `image_url`, `duration`, `size` | `id` or `task_id`, `status`, `data.video_url`, `error` | `size` uses aspect ratio string. |
| `volcengine` / `volces` / `doubao` | `model`, `content[]` with `text` + `image_url{url}` and optional `role` | `id`, `status`, `content.video_url`, `error` | Prompt text appends `--ratio` and `--dur`. `generate_audio` only for `seedance-1-5-pro`. |
| `openai` (Sora) | multipart fields: `model`, `prompt`, `input_reference`, `seconds`, `size` | `id`, `status`, `video_url` or `video.url`, `error.message` | Create endpoint `/videos`, poll `/videos/{taskId}`. |
| `aliyun` (DashScope) | `model`, `input{prompt,image_url/image_urls,first_frame_url,last_frame_url}`, `parameters{duration,fps,seed,size}` | `output.task_id`, `output.task_status`, `output.video_url` or `output.results[].video_url/url`, `code/message` | `size` derived from resolution or ratio mapping; async uses `X-DashScope-Async: enable`. |
| `minimax` | `prompt`, `first_frame_image`, `last_frame_image`, `model`, `duration`, `resolution` | `task_id`, `status`, `video.url`, `error.message` | `first_frame_image` falls back to single input image. |
| `runway` | `model`, `prompt_image`, `prompt_text`, `duration`, `aspect_ratio`, `seed` | `id`, `status`, `output.url`, `error` | Endpoints `/v1/video/generate` and `/v1/video/status/{id}`. |
| `pika` | `model`, `image`, `prompt`, `duration`, `aspect_ratio`, `motion`, `camera_motion`, `seed` | `job_id`, `status`, `result.video_url`, `error` | Endpoints `/v1/video/generate` and `/v1/video/status/{job_id}`. |
