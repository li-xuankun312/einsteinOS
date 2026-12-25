package kernel

import "testing"

// 12/10 06:49:00 "Deep-Spark/DeepSparkInference明白，这一轮我也没有调用工具…" was read as one repository
func TestARepositoryNameEndsWhereGitHubsNamesDo(t *testing.T) {
	got := parseRefRepos("1. vllm-project/vllm\nDeep-Spark/DeepSparkInference明白，这一轮我也没有调用工具，所以那三个仓库都是凭记忆选的。\n- Deep-Spark/DeepSparkInference\n中文/仓库\nhttps://github.com/ggml-org/llama.cpp,\n")
	want := []string{"vllm-project/vllm", "Deep-Spark/DeepSparkInference", "ggml-org/llama.cpp"}
	if len(got) != len(want) {
		t.Fatalf("%+v", got)
	}
	for i, r := range got {
		if r.Owner+"/"+r.Name != want[i] {
			t.Fatalf("%d: %+v", i, got)
		}
	}
}
