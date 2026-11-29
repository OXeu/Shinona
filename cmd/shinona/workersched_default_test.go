//go:build !nosqlite

package main

import "testing"

func registerWorkerSchedulingBenchmark(b *testing.B) {
	b.Run("WorkerScheduling", benchmarkWorkerScheduling)
}
