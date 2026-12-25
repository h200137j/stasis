package procutil

import (
	"os"
	"testing"
)

func BenchmarkGetMemory(b *testing.B) {
	pid := int32(os.Getpid())
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := GetMemory(pid); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkListProcesses(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := ListProcesses(); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFindByNames(b *testing.B) {
	names := map[string]bool{"bash": true}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		FindByNames(names)
	}
}
