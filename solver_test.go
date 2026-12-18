package main

import (
	"context"
	"math/rand/v2"
	"sync"
	"testing"
	"time"
	"unsafe"
)

func TestWorkerStatsCacheLineAlignment(t *testing.T) {
	if got := unsafe.Sizeof(WorkerStats{}); got != 64 {
		t.Fatalf("WorkerStats doit occuper exactement 64 octets (1 cache line), obtenu %d", got)
	}
}

func TestSortAndMakeBlock(t *testing.T) {
	p := newProblem(49, 5, 121, "test")
	b := p.makeBlock([]uint8{42, 3, 19, 1, 27})

	wantNums := [5]uint8{1, 3, 19, 27, 42}
	for i, want := range wantNums {
		if b.Nums[i] != want {
			t.Fatalf("bloc non trié à l'index %d : obtenu %d, attendu %d", i, b.Nums[i], want)
		}
	}

	seen := make(map[uint16]bool)
	for i := 0; i < p.PairsPerBlock; i++ {
		id := b.Pairs[i]
		if seen[id] {
			t.Fatalf("paire dupliquée %d dans makeBlock", id)
		}
		seen[id] = true
		pair := p.IDToPair[id]
		if p.PairLookup[pair[0]][pair[1]] != id || p.PairLookup[pair[1]][pair[0]] != id {
			t.Fatalf("incohérence PairLookup / IDToPair pour l'id %d", id)
		}
	}
}

func TestTampakis122CompletenessAndSurgery(t *testing.T) {
	p := newProblem(49, 5, 121, "c49")

	covered := make([]int, p.NumPairs)
	for i := range Tampakis122 {
		b := p.makeBlock(Tampakis122[i][:])
		for j := 0; j < p.PairsPerBlock; j++ {
			covered[b.Pairs[j]]++
		}
	}
	for id, count := range covered {
		if count == 0 {
			t.Fatalf("Tampakis122 ne couvre pas la paire %d (%v)", id, p.IDToPair[id])
		}
	}

	base121, _, orphans := performSurgery(p)
	if len(base121) != 121 {
		t.Fatalf("attendu 121 blocs après chirurgie, obtenu %d", len(base121))
	}

	recount := make([]int, p.NumPairs)
	for _, b := range base121 {
		for j := 0; j < p.PairsPerBlock; j++ {
			recount[b.Pairs[j]]++
		}
	}

	actualMissing := 0
	for _, c := range recount {
		if c == 0 {
			actualMissing++
		}
	}
	if actualMissing != len(orphans) {
		t.Fatalf("désaccord orphelines : performSurgery annonce %d, recomptage donne %d", len(orphans), actualMissing)
	}
}

func TestSparseDenseSetInvariants(t *testing.T) {
	p := newProblem(49, 5, 121, "c49")
	base121, _, _ := performSurgery(p)

	rng := rand.New(rand.NewPCG(42, 99))

	var cov pairCoverageState
	cov.init(p, base121, rng)

	for step := 0; step < 100_000; step++ {
		outIdx := rng.IntN(p.TargetBlocks)
		inBlock := p.generateRandomBlock(rng)
		cov.replaceBlock(outIdx, inBlock)

		if step%1000 == 0 {
			var expectedCounts [maxPairs]uint16
			for i := 0; i < p.TargetBlocks; i++ {
				for j := 0; j < p.PairsPerBlock; j++ {
					expectedCounts[cov.blocks[i].Pairs[j]]++
				}
			}

			var expectedMissing uint32
			for pairID := 0; pairID < p.NumPairs; pairID++ {
				if cov.pairCounts[pairID] != expectedCounts[pairID] {
					t.Fatalf("step %d : pairCounts[%d]=%d, attendu %d", step, pairID, cov.pairCounts[pairID], expectedCounts[pairID])
				}
				if expectedCounts[pairID] == 0 {
					expectedMissing++
					pos := cov.missingPos[pairID]
					if pos < 0 || int(pos) >= int(cov.missingCount) || cov.missingPairs[pos] != uint16(pairID) {
						t.Fatalf("step %d : index sparse/dense corrompu pour la paire %d", step, pairID)
					}
				} else if cov.missingPos[pairID] != -1 {
					t.Fatalf("step %d : paire couverte %d toujours marquée manquante (pos=%d)", step, pairID, cov.missingPos[pairID])
				}
			}
			if cov.missingCount != expectedMissing {
				t.Fatalf("step %d : missingCount=%d, attendu %d", step, cov.missingCount, expectedMissing)
			}
		}
	}
}

func TestDemoSteinerConvergence(t *testing.T) {
	p := newProblem(13, 4, 13, "C(13, 4, 2) = 13")
	state := &SolverState{
		bestMissing: uint32(p.NumPairs),
		bestBlocks:  make([]BlockWithPairs, p.TargetBlocks),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var stats WorkerStats
	var wg sync.WaitGroup
	wg.Add(1)
	go runBLSWorker(0, p, state, &stats, ctx, cancel, true, &wg)
	wg.Wait()

	if state.bestMissing != 0 {
		t.Fatalf("le solveur n'a pas convergé sur C(13,4,2)=13 : %d paires manquantes", state.bestMissing)
	}

	covered := make([]bool, p.NumPairs)
	for _, b := range state.bestBlocks {
		for i := 0; i < p.K; i++ {
			for j := i + 1; j < p.K; j++ {
				id := p.PairLookup[b.Nums[i]][b.Nums[j]]
				covered[id] = true
			}
		}
	}
	for id, ok := range covered {
		if !ok {
			t.Fatalf("paire %d non couverte dans la solution finale", id)
		}
	}
}
