package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/amu/gax/sdk"
	"github.com/amu/gax/sdk/model"
)

// runModels implements `gax models probe <provider/model>`: a read-only
// capability probe of one catalog model through the public sdk catalog. It
// never writes models.yml and prints the capabilities as one JSON object.
func runModels(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	_ = stdin
	if len(args) == 0 || args[0] != "probe" {
		fmt.Fprintln(stderr, "用法: gax models probe <provider/model> [选项]（只读探测模型能力，输出 JSON）")
		return exitBadInput
	}
	fs := flag.NewFlagSet("models probe", flag.ContinueOnError)
	var dataDir, modelsFile string
	fs.StringVar(&dataDir, "data-dir", envOr("GAX_DATA_DIR"), "")
	fs.StringVar(&modelsFile, "models-file", envOr("GAX_MODELS_FILE"), "")
	rest := args[1:]
	if !parseFlagSet(fs, rest, stderr) {
		return exitBadInput
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "用法: gax models probe <provider/model> [选项]（恰好一个 provider/model 参数）")
		return exitBadInput
	}
	providerID, modelID, ok := strings.Cut(fs.Arg(0), "/")
	if !ok || providerID == "" || modelID == "" {
		fmt.Fprintf(stderr, "模型引用 %q 无效（格式 provider/model）\n", fs.Arg(0))
		return exitBadInput
	}

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r, err := sdk.New(ctx, sdk.Options{DataDir: dataDir, ModelsFile: modelsFile})
	if err != nil {
		fmt.Fprintf(stderr, "Runtime 初始化失败（配置错误）: %v\n", err)
		return exitBadInput
	}
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = r.Close(cctx)
	}()
	caps, err := r.Providers().ProbeCapabilities(ctx, providerID, modelID)
	if err != nil {
		switch {
		case errors.Is(err, model.ErrCatalogNotFound), errors.Is(err, model.ErrCatalogInvalid),
			errors.Is(err, model.ErrCatalogCorrupt), errors.Is(err, model.ErrDiscoveryUnavailable):
			fmt.Fprintf(stderr, "无法探测 %s/%s: %v\n", providerID, modelID, err)
			return exitBadInput
		default:
			fmt.Fprintf(stderr, "探测失败: %v\n", err)
			return exitTaskFail
		}
	}
	if err := json.NewEncoder(stdout).Encode(caps); err != nil {
		fmt.Fprintf(stderr, "输出失败: %v\n", err)
		return exitTaskFail
	}
	return exitOK
}
