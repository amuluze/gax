package gate

import (
	"context"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/amu/gax/sdk/tool"
)

func TestGateMatrixAndCancellationK26(t *testing.T) {
	g := New()
	ctx := t.Context()
	root := t.TempDir()
	p1 := root + "/a.txt"
	p2 := root + "/b.txt"
	pathRes := func(p string) []tool.Resource { return []tool.Resource{{Kind: "path", Key: p}} }

	// Unknown read shares with known read, conflicts with known write.
	relUR, err := g.Acquire(ctx, root, tool.Read, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	relKR, err := g.Acquire(ctx, root, tool.Read, pathRes(p1), true)
	if err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	if _, err := g.Acquire(cctx, root, tool.Write, pathRes(p1), true); err == nil {
		t.Fatal("known write should block under unknown read")
	}
	relKR()
	relUR()

	// Known write on p1 conflicts with unknown read arriving AFTER it.
	relW1, err := g.Acquire(ctx, root, tool.Write, pathRes(p1), true)
	if err != nil {
		t.Fatal(err)
	}
	relW2, err := g.Acquire(ctx, root, tool.Write, pathRes(p2), true)
	if err != nil {
		t.Fatal("disjoint path write should run concurrently with known write: " + err.Error())
	}
	cctx2, cancel2 := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel2()
	if _, err := g.Acquire(cctx2, root, tool.Read, nil, false); err == nil {
		t.Fatal("unknown read must block behind known write")
	}
	relW2()
	relW1()

	// Exclusive unknown write and exec block everything.
	relUW, err := g.Acquire(ctx, root, tool.Write, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	cctx3, cancel3 := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel3()
	if _, err := g.Acquire(cctx3, root, tool.Read, pathRes(p2), true); err == nil {
		t.Fatal("known read must block under unknown exclusive write")
	}
	relUW()

	relExec, err := g.Acquire(ctx, root, tool.Exec, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	cctx4, cancel4 := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel4()
	if _, err := g.Acquire(cctx4, root, tool.Read, nil, false); err == nil {
		t.Fatal("read must block behind exec")
	}
	relExec()
}

func TestGateFIFOAndCancelWhileWaiting(t *testing.T) {
	g := New()
	ctx := t.Context()
	root := t.TempDir()
	p := root + "/x"
	res := []tool.Resource{{Kind: "path", Key: p}}
	rel, err := g.Acquire(ctx, root, tool.Write, res, true)
	if err != nil {
		t.Fatal(err)
	}
	waitQueue := func(want int) {
		deadline := time.Now().Add(2 * time.Second)
		for {
			g.mu.Lock()
			n := len(g.queue)
			g.mu.Unlock()
			if n >= want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("queue length %d never reached %d", n, want)
			}
			runtime.Gosched()
		}
	}
	var mu sync.Mutex
	var order []string
	firstEntered := make(chan struct{})
	firstRelease := make(chan struct{})
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		r, e := g.Acquire(ctx, root, tool.Read, res, true)
		if e == nil {
			close(firstEntered)
			<-firstRelease
			mu.Lock()
			order = append(order, "first")
			mu.Unlock()
			r()
		}
	}()
	waitQueue(1)
	go func() {
		defer wg.Done()
		r, e := g.Acquire(ctx, root, tool.Read, res, true)
		if e == nil {
			mu.Lock()
			order = append(order, "second")
			mu.Unlock()
			r()
		}
	}()
	waitQueue(2)
	// Third waiter cancels while queued: never acquires or blocks others.
	cctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, e := g.Acquire(cctx, root, tool.Exec, nil, false)
		if e == nil {
			t.Error("canceled waiter acquired")
		}
	}()
	cancel()
	<-done
	rel()
	close(firstRelease)
	wg.Wait()
	if len(order) != 2 || !((order[0] == "first" && order[1] == "second") || (order[0] == "second" && order[1] == "first")) {
		t.Fatalf("expected both queued readers to complete after release: %v", order)
	}
}
