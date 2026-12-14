// Command intentdump embeds a JSONL corpus with the PRODUCTION embedder.
//
// It exists so the decision head is trained on exactly the vectors the
// runtime will see: same GGUF, same pooling, same prompt recipe, same
// L2 normalisation. A head trained on vectors from another encoder (or a
// different truncation) drifts from the serving path, and the drift shows up
// as "the head was fine in the notebook" and wrong in the product.
//
// Usage:
//
//	intentdump -model <path.gguf> -in corpus.jsonl -out vecs.jsonl [-role classification|none]
//
// Input lines:  {"id":"...","text":"..."}
// Output lines: {"id":"...","vec":"<base64 float32 LE>","dim":1024}
//
// The vector is float32 little-endian and L2-normalised by the embedder, so
// the Python side reads it with numpy.frombuffer(dtype="<f4").
package main

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"strings"

	"github.com/RapidAI/CodeClaw/corelib/embedding"
)

func main() {
	model := flag.String("model", "", "path to Qwen3-Embedding GGUF")
	inPath := flag.String("in", "", "input jsonl (id/text)")
	outPath := flag.String("out", "", "output jsonl (id/vec)")
	roleName := flag.String("role", "classification", "embedding role: classification | none")
	batchSize := flag.Int("batch", 8, "batch size")
	flag.Parse()

	if *model == "" || *inPath == "" || *outPath == "" {
		fmt.Fprintln(os.Stderr, "usage: intentdump -model <gguf> -in <corpus.jsonl> -out <vecs.jsonl>")
		os.Exit(2)
	}
	role := embedding.RoleClassification
	if strings.EqualFold(*roleName, "none") {
		role = embedding.RoleNone
	} else if !strings.EqualFold(*roleName, "classification") {
		fmt.Fprintf(os.Stderr, "unknown role %q (want classification|none)\n", *roleName)
		os.Exit(2)
	}

	in, err := os.Open(*inPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "open input:", err)
		os.Exit(1)
	}
	defer in.Close()

	out, err := os.Create(*outPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, "create output:", err)
		os.Exit(1)
	}
	defer out.Close()

	fmt.Fprintln(os.Stderr, "loading embedder:", *model)
	emb, err := embedding.NewEmbedderFromFile(*model, 0)
	if err != nil {
		fmt.Fprintln(os.Stderr, "load embedder:", err)
		os.Exit(1)
	}
	defer emb.Close()

	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 1<<24)
	enc := json.NewEncoder(out)
	enc.SetEscapeHTML(false)

	batch := make([]string, 0, *batchSize)
	ids := make([]string, 0, *batchSize)
	total := 0

	flush := func() error {
		if len(batch) == 0 {
			return nil
		}
		vecs, err := embedding.EmbedBatchAs(emb, batch, role)
		if err != nil {
			return err
		}
		for i, id := range ids {
			v := vecs[i]
			buf := make([]byte, 4*len(v))
			for j, f := range v {
				binary.LittleEndian.PutUint32(buf[4*j:], math.Float32bits(f))
			}
			rec := map[string]any{
				"id":  id,
				"vec": base64.StdEncoding.EncodeToString(buf),
				"dim": len(v),
			}
			if err := enc.Encode(rec); err != nil {
				return err
			}
		}
		total += len(ids)
		batch = batch[:0]
		ids = ids[:0]
		return nil
	}

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			fmt.Fprintln(os.Stderr, "bad input line:", err)
			os.Exit(1)
		}
		id, _ := rec["id"].(string)
		text, _ := rec["text"].(string)
		batch = append(batch, text)
		ids = append(ids, id)
		if len(batch) >= *batchSize {
			if err := flush(); err != nil {
				fmt.Fprintln(os.Stderr, "embed:", err)
				os.Exit(1)
			}
		}
	}
	if err := sc.Err(); err != nil {
		fmt.Fprintln(os.Stderr, "scan:", err)
		os.Exit(1)
	}
	if err := flush(); err != nil {
		fmt.Fprintln(os.Stderr, "embed:", err)
		os.Exit(1)
	}
	fmt.Fprintf(os.Stderr, "wrote %d vectors\n", total)
}