package main

import (
	"context"
	"flag"
	"fmt"
	"math/rand/v2"
	"os"
	"os/signal"
	"runtime"
	"runtime/pprof"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	maxV      = 64
	maxK      = 8
	maxPairs  = (maxV * (maxV - 1)) / 2
	maxBlocks = 128
)

type Block [maxK]uint8

type BlockWithPairs struct {
	Nums  Block
	Pairs [28]uint16 // C(maxK, 2) = 28 max
}

type Problem struct {
	Name          string
	V             int
	K             int
	NumPairs      int
	PairsPerBlock int
	TargetBlocks  int
	PairLookup    [maxV + 1][maxV + 1]uint16
	IDToPair      [maxPairs][2]uint8
	InitialBlocks []BlockWithPairs
}

// WorkerStats is padded to 64 bytes (one L1 cache line) to avoid inter-core false sharing.
type WorkerStats struct {
	Transitions uint64
	_           [56]byte
}

type SolverState struct {
	mu          sync.Mutex
	bestMissing uint32
	bestBlocks  []BlockWithPairs
}

type pairCoverageState struct {
	numPairs      int
	pairsPerBlock int
	targetBlocks  int
	blocks        [maxBlocks]BlockWithPairs
	pairCounts    [maxPairs]uint16
	missingPairs  [maxPairs]uint16
	missingPos    [maxPairs]int16
	missingCount  uint32
}

func (s *pairCoverageState) init(p *Problem, initial []BlockWithPairs, rng *rand.Rand) {
	s.numPairs = p.NumPairs
	s.pairsPerBlock = p.PairsPerBlock
	s.targetBlocks = p.TargetBlocks
	clear(s.pairCounts[:])

	if len(initial) == p.TargetBlocks {
		copy(s.blocks[:p.TargetBlocks], initial)
	} else {
		for i := 0; i < p.TargetBlocks; i++ {
			s.blocks[i] = p.generateRandomBlock(rng)
		}
	}

	for i := 0; i < p.TargetBlocks; i++ {
		for j := 0; j < p.PairsPerBlock; j++ {
			s.pairCounts[s.blocks[i].Pairs[j]]++
		}
	}

	for pairID := 0; pairID < p.NumPairs; pairID++ {
		s.missingPos[pairID] = -1
	}

	s.missingCount = 0
	for pairID := uint16(0); pairID < uint16(p.NumPairs); pairID++ {
		if s.pairCounts[pairID] == 0 {
			s.missingPos[pairID] = int16(s.missingCount)
			s.missingPairs[s.missingCount] = pairID
			s.missingCount++
		}
	}
}

func (s *pairCoverageState) replaceBlock(idx int, inBlock BlockWithPairs) {
	outB := s.blocks[idx]

	for j := 0; j < s.pairsPerBlock; j++ {
		pairID := outB.Pairs[j]
		if s.pairCounts[pairID] == 1 {
			s.missingPos[pairID] = int16(s.missingCount)
			s.missingPairs[s.missingCount] = pairID
			s.missingCount++
		}
		s.pairCounts[pairID]--
	}

	for j := 0; j < s.pairsPerBlock; j++ {
		pairID := inBlock.Pairs[j]
		if s.pairCounts[pairID] == 0 {
			idxToRemove := s.missingPos[pairID]
			lastPair := s.missingPairs[s.missingCount-1]
			s.missingPairs[idxToRemove] = lastPair
			s.missingPos[lastPair] = idxToRemove
			s.missingPos[pairID] = -1
			s.missingCount--
		}
		s.pairCounts[pairID]++
	}

	s.blocks[idx] = inBlock
}

func sortBlock(a *Block, k int) {
	for i := 1; i < k; i++ {
		x := a[i]
		j := i - 1
		for j >= 0 && a[j] > x {
			a[j+1] = a[j]
			j--
		}
		a[j+1] = x
	}
}

func newProblem(v, k, targetBlocks int, name string) *Problem {
	if v > maxV || k > maxK || targetBlocks > maxBlocks {
		panic("paramètres hors limites statiques du solveur")
	}

	p := &Problem{
		Name:          name,
		V:             v,
		K:             k,
		NumPairs:      (v * (v - 1)) / 2,
		PairsPerBlock: (k * (k - 1)) / 2,
		TargetBlocks:  targetBlocks,
	}

	var id uint16
	for i := 1; i <= v; i++ {
		for j := i + 1; j <= v; j++ {
			p.PairLookup[i][j] = id
			p.PairLookup[j][i] = id
			p.IDToPair[id] = [2]uint8{uint8(i), uint8(j)}
			id++
		}
	}
	return p
}

func (p *Problem) makeBlock(raw []uint8) BlockWithPairs {
	var b BlockWithPairs
	for i := 0; i < p.K; i++ {
		b.Nums[i] = raw[i]
	}
	sortBlock(&b.Nums, p.K)

	idx := 0
	for i := 0; i < p.K; i++ {
		for j := i + 1; j < p.K; j++ {
			b.Pairs[idx] = p.PairLookup[b.Nums[i]][b.Nums[j]]
			idx++
		}
	}
	return b
}

var Tampakis122 = [122][5]uint8{
	{1, 2, 4, 22, 23}, {1, 2, 12, 15, 16}, {1, 2, 13, 14, 44}, {1, 3, 4, 19, 20},
	{1, 3, 41, 42, 49}, {1, 3, 45, 46, 48}, {1, 5, 6, 7, 17}, {1, 8, 33, 36, 39},
	{1, 8, 34, 35, 40}, {1, 9, 26, 28, 31}, {1, 9, 27, 29, 32}, {1, 10, 25, 38, 47},
	{1, 11, 30, 37, 43}, {1, 18, 19, 21, 24}, {2, 3, 5, 35, 39}, {2, 6, 10, 11, 20},
	{2, 6, 33, 38, 40}, {2, 6, 34, 36, 37}, {2, 7, 18, 42, 48}, {2, 7, 41, 43, 45},
	{2, 8, 9, 21, 24}, {2, 8, 19, 31, 32}, {2, 17, 46, 47, 49}, {2, 19, 25, 26, 27},
	{2, 19, 28, 29, 30}, {3, 6, 8, 23, 24}, {3, 7, 25, 28, 32}, {3, 9, 10, 12, 44},
	{3, 9, 11, 13, 15}, {3, 14, 29, 34, 43}, {3, 16, 26, 33, 47}, {3, 17, 27, 30, 31},
	{3, 18, 22, 36, 40}, {3, 20, 21, 37, 38}, {4, 5, 20, 21, 24}, {4, 6, 9, 17, 18},
	{4, 6, 25, 29, 31}, {4, 6, 26, 30, 32}, {4, 7, 9, 26, 30}, {4, 8, 41, 47, 48},
	{4, 8, 42, 43, 46}, {4, 9, 33, 35, 37}, {4, 9, 34, 38, 39}, {4, 10, 13, 16, 19},
	{4, 11, 12, 14, 19}, {4, 15, 27, 36, 45}, {4, 28, 40, 44, 49}, {5, 8, 22, 27, 28},
	{5, 9, 19, 41, 46}, {5, 10, 31, 37, 48}, {5, 11, 32, 38, 42}, {5, 12, 29, 40, 47},
	{5, 13, 26, 36, 43}, {5, 14, 16, 18, 23}, {5, 15, 30, 34, 49}, {5, 25, 33, 44, 45},
	{6, 7, 12, 13, 21}, {6, 14, 27, 39, 46}, {6, 15, 19, 22, 44}, {6, 16, 28, 35, 41},
	{6, 19, 42, 45, 47}, {6, 19, 43, 48, 49}, {7, 8, 10, 14, 15}, {7, 11, 27, 35, 47},
	{7, 16, 31, 38, 49}, {7, 17, 20, 22, 24}, {7, 19, 23, 33, 34}, {7, 19, 37, 39, 40},
	{7, 29, 36, 44, 46}, {8, 11, 16, 17, 44}, {8, 12, 26, 38, 45}, {8, 13, 29, 37, 49},
	{8, 18, 20, 25, 30}, {9, 14, 25, 40, 48}, {9, 16, 30, 36, 42}, {9, 20, 23, 43, 47},
	{9, 21, 22, 45, 49}, {10, 17, 28, 39, 43}, {10, 18, 26, 34, 46}, {10, 21, 32, 36, 41},
	{10, 22, 29, 35, 42}, {10, 23, 30, 40, 45}, {10, 24, 27, 33, 49}, {11, 18, 29, 33, 41},
	{11, 21, 31, 40, 46}, {11, 22, 26, 39, 48}, {11, 23, 25, 36, 49}, {11, 24, 28, 34, 45},
	{12, 17, 25, 34, 42}, {12, 18, 32, 39, 49}, {12, 20, 28, 36, 48}, {12, 22, 31, 33, 43},
	{12, 23, 27, 37, 41}, {12, 24, 30, 35, 46}, {13, 17, 30, 33, 48}, {13, 18, 31, 35, 45},
	{13, 20, 27, 40, 42}, {13, 22, 32, 34, 47}, {13, 23, 28, 38, 46}, {13, 24, 25, 39, 41},
	{14, 17, 32, 37, 45}, {14, 20, 26, 35, 49}, {14, 21, 28, 33, 42}, {14, 22, 30, 38, 41},
	{14, 24, 31, 36, 47}, {15, 17, 26, 40, 41}, {15, 18, 28, 37, 47}, {15, 20, 32, 33, 46},
	{15, 21, 25, 35, 43}, {15, 23, 31, 39, 42}, {15, 24, 29, 38, 48}, {16, 20, 29, 39, 45},
	{16, 21, 27, 34, 48}, {16, 22, 25, 37, 46}, {16, 24, 32, 40, 43}, {17, 19, 35, 36, 38},
	{17, 21, 23, 26, 29}, {18, 27, 38, 43, 44}, {20, 31, 34, 41, 44}, {21, 30, 39, 44, 47},
	{23, 32, 35, 44, 48}, {24, 26, 37, 42, 44},
}

func performSurgery(p *Problem) ([]BlockWithPairs, int, []uint16) {
	parsed := make([]BlockWithPairs, len(Tampakis122))
	var pairCounts [maxPairs]int

	for i := range Tampakis122 {
		parsed[i] = p.makeBlock(Tampakis122[i][:])
		for j := 0; j < p.PairsPerBlock; j++ {
			pairCounts[parsed[i].Pairs[j]]++
		}
	}

	weakestIdx := -1
	minUnique := p.PairsPerBlock + 1

	for i, b := range parsed {
		uniques := 0
		for j := 0; j < p.PairsPerBlock; j++ {
			if pairCounts[b.Pairs[j]] == 1 {
				uniques++
			}
		}
		if uniques < minUnique {
			minUnique = uniques
			weakestIdx = i
		}
	}

	weakest := parsed[weakestIdx]
	var orphanPairs []uint16
	for j := 0; j < p.PairsPerBlock; j++ {
		pairID := weakest.Pairs[j]
		if pairCounts[pairID] == 1 {
			orphanPairs = append(orphanPairs, pairID)
		}
	}

	base121 := make([]BlockWithPairs, 0, p.TargetBlocks)
	for i, b := range parsed {
		if i != weakestIdx {
			base121 = append(base121, b)
		}
	}
	return base121, weakestIdx, orphanPairs
}

func (p *Problem) generateRandomBlock(rng *rand.Rand) BlockWithPairs {
	var chosen [maxK]uint8
	for count := 0; count < p.K; {
		cand := uint8(rng.IntN(p.V)) + 1
		already := false
		for i := 0; i < count; i++ {
			if chosen[i] == cand {
				already = true
				break
			}
		}
		if !already {
			chosen[count] = cand
			count++
		}
	}
	return p.makeBlock(chosen[:p.K])
}

func (p *Problem) generateGuidedCandidate(targetPair uint16, rng *rand.Rand) BlockWithPairs {
	pair := p.IDToPair[targetPair]
	var chosen [maxK]uint8
	chosen[0] = pair[0]
	chosen[1] = pair[1]

	for count := 2; count < p.K; {
		cand := uint8(rng.IntN(p.V)) + 1
		already := false
		for i := 0; i < count; i++ {
			if chosen[i] == cand {
				already = true
				break
			}
		}
		if !already {
			chosen[count] = cand
			count++
		}
	}
	return p.makeBlock(chosen[:p.K])
}

func runBLSWorker(
	id int,
	p *Problem,
	state *SolverState,
	stats *WorkerStats,
	ctx context.Context,
	cancel context.CancelFunc,
	stopOnOptimal bool,
	wg *sync.WaitGroup,
) {
	defer wg.Done()

	rng := rand.New(rand.NewPCG(uint64(time.Now().UnixNano()), uint64(id)*0x517CC1B727220A95+1))

	var cov pairCoverageState
	cov.init(p, p.InitialBlocks, rng)

	var pairWeights [maxPairs]uint16
	for pairID := 0; pairID < p.NumPairs; pairID++ {
		pairWeights[pairID] = 1
	}

	localBestMissing := cov.missingCount
	stagnation := 0
	const maxStagnation = 200

	for {
		stats.Transitions++

		if (stats.Transitions & 0x7FFF) == 0 {
			select {
			case <-ctx.Done():
				return
			default:
			}
		}

		if cov.missingCount == 0 {
			state.mu.Lock()
			if state.bestMissing > 0 {
				state.bestMissing = 0
				copy(state.bestBlocks, cov.blocks[:p.TargetBlocks])
				fmt.Printf("\n🏆 [SOLUTION COMPLÈTE - WORKER #%d] %d BLOCS COUVRENT %d PAIRES !\n",
					id, p.TargetBlocks, p.NumPairs)
			}
			state.mu.Unlock()
			if stopOnOptimal {
				cancel()
			}
			return
		}

		targetPair := cov.missingPairs[rng.IntN(int(cov.missingCount))]
		candBlock := p.generateGuidedCandidate(targetPair, rng)

		bestBlockToReplace := -1
		bestGain := -1_000_000

		for trial := 0; trial < 12; trial++ {
			outIdx := rng.IntN(p.TargetBlocks)
			outB := cov.blocks[outIdx]

			gain := 0
			for j := 0; j < p.PairsPerBlock; j++ {
				pairID := outB.Pairs[j]
				if cov.pairCounts[pairID] == 1 {
					gain -= int(pairWeights[pairID])
				}
			}
			for j := 0; j < p.PairsPerBlock; j++ {
				pairID := candBlock.Pairs[j]
				if cov.pairCounts[pairID] == 0 {
					gain += int(pairWeights[pairID])
				}
			}

			if gain > bestGain {
				bestGain = gain
				bestBlockToReplace = outIdx
			}
		}

		allowDegradation := (stagnation > maxStagnation/2) && (cov.missingCount <= localBestMissing+2)

		if bestBlockToReplace >= 0 && (bestGain > 0 || allowDegradation) {
			cov.replaceBlock(bestBlockToReplace, candBlock)

			if cov.missingCount < localBestMissing {
				localBestMissing = cov.missingCount
				stagnation = 0

				state.mu.Lock()
				if cov.missingCount < state.bestMissing {
					state.bestMissing = cov.missingCount
					copy(state.bestBlocks, cov.blocks[:p.TargetBlocks])
					fmt.Printf("\n⭐ [NOUVEL OPTIMUM GLOBAL] %d paires manquantes / %d (Worker #%d)\n",
						cov.missingCount, p.NumPairs, id)
				}
				state.mu.Unlock()
			} else {
				stagnation++
			}
		} else {
			stagnation++
		}

		if stagnation > maxStagnation {
			for i := uint32(0); i < cov.missingCount; i++ {
				pairWeights[cov.missingPairs[i]] += 2
			}
			stagnation = 0
		}
	}
}

func saveSolution(path string, blocks []BlockWithPairs, k int) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()

	for _, b := range blocks {
		if _, err := fmt.Fprintf(f, "%v\n", b.Nums[:k]); err != nil {
			return err
		}
	}
	return f.Sync()
}

func main() {
	preset := flag.String("preset", "c49", "Instance à résoudre : 'c49' (C(49,5,2)=121) ou 'demo' (C(13,4,2)=13)")
	runDuration := flag.Duration("duration", 60*time.Minute, "Durée maximale d'exécution")
	numWorkers := flag.Int("workers", runtime.NumCPU(), "Nombre de workers parallèles")
	cpuprofile := flag.String("cpuprofile", "", "Chemin d'export pprof CPU")
	outPath := flag.String("out", "solution_optimal.txt", "Fichier de sortie si 0 paire manquante")
	flag.Parse()

	if *cpuprofile != "" {
		f, err := os.Create(*cpuprofile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "Erreur création cpuprofile : %v\n", err)
			os.Exit(1)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			f.Close()
			fmt.Fprintf(os.Stderr, "Erreur démarrage pprof : %v\n", err)
			os.Exit(1)
		}
		defer func() {
			pprof.StopCPUProfile()
			_ = f.Close()
		}()
	}

	var problem *Problem
	switch *preset {
	case "demo":
		problem = newProblem(13, 4, 13, "C(13, 4, 2) = 13 [Steiner S(2,4,13)]")
	case "c49":
		problem = newProblem(49, 5, 121, "C(49, 5, 2) = 121 [Record ouvert]")
	default:
		fmt.Fprintf(os.Stderr, "Preset inconnu %q (attendu : 'c49' ou 'demo')\n", *preset)
		os.Exit(1)
	}

	fmt.Println("================================================================================")
	fmt.Printf("🔬 C+B FAST ENGINE: O(1) INCREMENTAL + HARDWARE-ALIGNED BLS\n")
	fmt.Printf("   Instance: %s | Runtime: %s | Workers: %d\n", problem.Name, runtime.Version(), *numWorkers)
	fmt.Println("================================================================================")

	initialBest := uint32(problem.NumPairs)
	if *preset == "c49" {
		base121, weakestIdx, orphanPairs := performSurgery(problem)
		problem.InitialBlocks = base121
		initialBest = uint32(len(orphanPairs))
		fmt.Printf("✂️  Chirurgie : Bloc éliminé #%d : %v\n", weakestIdx+1, Tampakis122[weakestIdx])
		fmt.Printf("   Brèche initiale créée : %d paires orphelines : %v\n", len(orphanPairs), orphanPairs)
	} else {
		fmt.Println("🎲 Démarrage à froid (blocs aléatoires) — convergence attendue < 1s")
	}

	state := &SolverState{
		bestMissing: initialBest,
		bestBlocks:  make([]BlockWithPairs, problem.TargetBlocks),
	}
	if len(problem.InitialBlocks) == problem.TargetBlocks {
		copy(state.bestBlocks, problem.InitialBlocks)
	}

	ctx, cancel := context.WithTimeout(context.Background(), *runDuration)
	defer cancel()

	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigChan
		fmt.Println("\n[!] Arrêt demandé. Finalisation...")
		cancel()
	}()

	workerStats := make([]WorkerStats, *numWorkers)
	startTime := time.Now()

	go func() {
		ticker := time.NewTicker(1 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				elapsed := time.Since(startTime).Seconds()
				var totalTrans uint64
				for w := 0; w < *numWorkers; w++ {
					totalTrans += atomic.LoadUint64(&workerStats[w].Transitions)
				}
				state.mu.Lock()
				best := state.bestMissing
				state.mu.Unlock()

				mips := float64(totalTrans) / elapsed / 1_000_000.0
				fmt.Printf("\r⏱  [%04.0fs] Transitions: %d (%.2f M/s) | Min manquantes: %d",
					elapsed, totalTrans, mips, best)
			}
		}
	}()

	var wg sync.WaitGroup
	for w := 0; w < *numWorkers; w++ {
		wg.Add(1)
		go runBLSWorker(w, problem, state, &workerStats[w], ctx, cancel, true, &wg)
	}
	wg.Wait()

	elapsed := time.Since(startTime)
	var totalTrans uint64
	for w := 0; w < *numWorkers; w++ {
		totalTrans += atomic.LoadUint64(&workerStats[w].Transitions)
	}

	state.mu.Lock()
	finalMissing := state.bestMissing
	finalBlocks := append([]BlockWithPairs(nil), state.bestBlocks...)
	state.mu.Unlock()

	fmt.Println("\n\n================================================================================")
	fmt.Printf("🏁 RÉSULTATS DU RUN (Durée: %v)\n", elapsed)
	fmt.Printf("   Transitions totales                : %d\n", totalTrans)
	if elapsed.Seconds() > 0 {
		fmt.Printf("   Débit moyen combiné                : %.2f Millions transitions/sec\n",
			float64(totalTrans)/elapsed.Seconds()/1_000_000.0)
	}
	fmt.Printf("   Meilleur résultat                  : %d paires manquantes sur %d\n",
		finalMissing, problem.NumPairs)
	fmt.Println("================================================================================")

	if finalMissing == 0 {
		if err := saveSolution(*outPath, finalBlocks, problem.K); err != nil {
			fmt.Fprintf(os.Stderr, "❌ Erreur sauvegarde solution : %v\n", err)
			os.Exit(1)
		}
		fmt.Printf("\n🎉 SOLUTION OPTIMALE SAUVEGARDÉE dans %q\n", *outPath)
	}
}
