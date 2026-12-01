package sched

import (
	"fmt"

	"github.com/amenyxia/llbox/internal/detect"
)

// Capacity derives resources from hardware facts: "gpu<N>" per GPU (VRAM;
// Apple's is the GPU working set) and "ram".
func Capacity(f *detect.Facts) Resources {
	r := Resources{}
	if f == nil {
		return r
	}
	if f.RAM > 0 {
		r["ram"] = Bytes(f.RAM)
	}
	for i, g := range f.GPUs {
		if g.VRAM > 0 {
			r[fmt.Sprintf("gpu%d", i)] = Bytes(g.VRAM)
		}
	}
	return r
}

// estimateOverhead covers the KV cache and compute buffers of a modest
// context; declared claims replace estimates when this is too rough.
const estimateOverhead = 768 << 20

// Estimate guesses what a model needs from its weight files: weights plus
// 10% and a fixed overhead, on the GPUs (split by VRAM, as llama.cpp does by
// default) when offloading, else in RAM. It returns nil when size is unknown.
func Estimate(weights int64, f *detect.Facts, offload bool) Resources {
	if weights <= 0 {
		return nil
	}
	need := Bytes(weights + weights/10 + estimateOverhead)
	capa := Capacity(f)
	var total Bytes
	var gpus []string
	if f != nil {
		for i := range f.GPUs {
			name := fmt.Sprintf("gpu%d", i)
			if capa[name] > 0 {
				gpus = append(gpus, name)
				total += capa[name]
			}
		}
	}
	if !offload || total == 0 {
		return Resources{"ram": need}
	}
	out := Resources{}
	var given Bytes
	for i, g := range gpus {
		share := Bytes(float64(need) * float64(capa[g]) / float64(total))
		if i == len(gpus)-1 {
			share = need - given
		}
		out[g] = share
		given += share
	}
	return out
}
