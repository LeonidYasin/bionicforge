# Running a Free/GPU Model in Google Colab for BionicForge

You can run any OpenAI-compatible server (`vLLM`, `llama-cpp-python`, `Ollama`) inside Google Colab (T4 / L4 / A100) and connect it to **BionicForge** over HTTPS using Cloudflare Quick Tunnel.

## 1. Run in a Colab Cell (`vLLM` + `cloudflared`)
```python
!pip -q install vllm
!wget -q -O /usr/local/bin/cloudflared https://github.com/cloudflare/cloudflared/releases/latest/download/cloudflared-linux-amd64
!chmod +x /usr/local/bin/cloudflared

import subprocess, re, time

# Start OpenAI-compatible API on port 8000 (example: Qwen2.5-Coder-7B-Instruct-AWQ)
vllm = subprocess.Popen([
    "python3", "-m", "vllm.entrypoints.openai.api_server",
    "--model", "Qwen/Qwen2.5-Coder-7B-Instruct-AWQ",
    "--quantization", "awq",
    "--max-model-len", "32768",
    "--enable-auto-tool-choice",
    "--tool-call-parser", "hermes",
    "--port", "8000"
])

tunnel = subprocess.Popen(
    ["cloudflared", "tunnel", "--url", "http://127.0.0.1:8000"],
    stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True
)
for line in tunnel.stdout:
    m = re.search(r"https://[a-z0-9-]+\.trycloudflare\.com", line)
    if m:
        print("BionicForge Colab Endpoint:", m.group(0) + "/v1")
        break
```

## 2. Connect in BionicForge
1. Open **Settings → Google Colab Endpoint (`/v1`)** and paste `https://xxxx.trycloudflare.com/v1`.
2. Leave **Colab Model ID** empty (auto-discovered from `/v1/models`) or enter the exact model ID.
3. Choose **`colab/<model>`** in the top model dropdown or set **Route Mode** to `colab`.
