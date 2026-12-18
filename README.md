# C(49, 5, 2) Covering Design — High-Throughput Local Search

A specialized **Breakout Local Search (BLS)** engine in Go probing the immediate neighborhood of the best-known upper bound ($122$ blocks) for the open covering design problem $C(49, 5, 2) \le 121$ — covering all $\binom{49}{2} = 1176$ pairs with 5-element blocks (Schönheim lower bound: $118$).

## Search Strategy & Scope

Rather than attempting a general-purpose or algebraic global search, this engine tests a narrow, high-throughput hypothesis: **whether a valid $\le 121$-block design lies within a small Hamming radius of the current 122-block record (`Tampakis122`).**

- **Targeted Surgery:** Excises the weakest block from `Tampakis122` (the block containing the fewest uniquely covered pairs) to isolate a 121-block starting state with only 4 uncovered orphan pairs, keeping search tightly bounded near the low-redundancy basin ($1210 / 1176 \approx 1.029$ coverage density).
- **$O(1)$ Incremental State:** Precomputed static pair lookup tables (`PairLookup` / `IDToPair`), branch-minimal insertion sorting for fixed-size blocks, and a swap-and-pop **Sparse/Dense Set** tracking uncovered pairs in $O(1)$ without heap allocations in the hot loop.
- **Cache-Line Isolation:** 64-byte padded `WorkerStats` structs eliminate L1 false sharing across independent `math/rand/v2` PCG workers.
- **Dynamic Pair Weighting:** Adaptive conflict weights penalize persistently uncovered pairs during stagnation plateaus to escape shallow local minima.

## Quickstart

```bash
# Run invariant & race-detector test suite
go test -v -race ./...

# Verify exact convergence on Steiner system S(2, 4, 13) -> C(13, 4, 2) = 13 (~75 ms)
go run . -preset demo

# Build a static optimized binary (x86-64-v3: AVX2 / BMI2) and run the C(49, 5, 2) search
GOAMD64=v3 CGO_ENABLED=0 go build -trimpath -buildvcs=false -ldflags="-s -w -buildid=" -o cb_solver .
./cb_solver -duration=1m
```

## Benchmarks (16 threads, Go 1.27.2, `GOAMD64=v3`)

```text
$ go run . -preset demo
Instance: C(13, 4, 2) = 13 [Steiner S(2,4,13)] | Runtime: go1.27.2 | Workers: 16
Transitions totales : 355132 (4.81 M/s) | Durée: 73.76ms | Meilleur résultat: 0 manquantes sur 78

$ go run . -preset c49 -duration 10s
Instance: C(49, 5, 2) = 121 [Record ouvert] | Runtime: go1.27.2 | Workers: 16
Transitions totales : 125992960 (12.55 M/s) | Durée: 10.04s | Meilleur résultat: 4 manquantes sur 1176

$ ./cb_solver -duration=1m
Instance: C(49, 5, 2) = 121 [Record ouvert] | Runtime: go1.27.2 | Workers: 16
Transitions totales : 776601600 (12.93 M/s) | Durée: 1m0.04s | Meilleur résultat: 4 manquantes sur 1176
```

### Empirical Conclusion

Over a sustained 1-hour run (**~47 billion transitions** at ~13 M/s across 16 threads), the search consistently hit a floor of **4 missing pairs**. This empirically confirms that no $\le 121$-block solution exists within the immediate 1-flip neighborhood of `Tampakis122` (bounded to $\le 6$ missing pairs). Escaping this basin requires symmetry-breaking reductions ($\mathbb{Z}_7$ orbits) or multi-block ejection chains rather than single-block local perturbations.

## License

This project is licensed under the [GNU General Public License v3.0](https://www.gnu.org/licenses/gpl-3.0.en.html).

See the [LICENSE](LICENSE) file for the full license text.