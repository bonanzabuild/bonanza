// resolvetagload is a load generator for the ResolveTag path of
// bonanza_storage_frontend.
//
// It first writes a set of tags pointing to small leaf objects, using
// the same dag.Uploader path as bonanza_builder. It then resolves tags
// through the same client as bonanza_builder, mixing lookups of
// existing tags (hits) with lookups of absent tags (misses), mimicking
// its cache lookups. Calls are either issued at a fixed rate, or with a
// fixed number of them in flight.
//
// Usage:
//
//	resolvetagload -socket $STATE_PATH/bonanza_storage_frontend.sock -rate 1500 -duration 60s
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"flag"
	"fmt"
	"log"
	"math/rand/v2"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	model_core "bonanza.build/pkg/model/core"
	"bonanza.build/pkg/model/core/buffered"
	dag_pb "bonanza.build/pkg/proto/storage/dag"
	object_pb "bonanza.build/pkg/proto/storage/object"
	tag_pb "bonanza.build/pkg/proto/storage/tag"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/tag"
	tag_grpc "bonanza.build/pkg/storage/tag/grpc"

	"github.com/buildbarn/bb-storage/pkg/clock"
	"github.com/buildbarn/bb-storage/pkg/eviction"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
)

var (
	socket      = flag.String("socket", "", "Path of the storage frontend's UNIX socket")
	tagsCount   = flag.Int("tags", 20000, "Number of tags to create")
	hitFraction = flag.Float64("hit-fraction", 0.5, "Fraction of lookups for tags that exist")
	rate        = flag.Float64("rate", 1500, "ResolveTag calls per second, if -concurrency is not set")
	concurrency = flag.Int("concurrency", 0, "If set, the number of ResolveTag calls that are kept in flight, instead of issuing them at a fixed rate")
	duration    = flag.Duration("duration", 60*time.Second, "Duration of the load phase")
	seed        = flag.Uint64("seed", uint64(time.Now().UnixNano()), "Random seed")
	instance    = flag.String("instance", "resolvetagload", "Instance name")
)

type createdObjectMonitor struct{}

func (createdObjectMonitor) ReportWritten(sizeBytes int) {}

func keyHash(i int) [sha256.Size]byte {
	var b [16]byte
	binary.LittleEndian.PutUint64(b[:], *seed)
	binary.LittleEndian.PutUint64(b[8:], uint64(i))
	return sha256.Sum256(b[:])
}

func main() {
	flag.Parse()
	ctx := context.Background()

	conn, err := grpc.NewClient("unix://"+*socket, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		log.Fatal(err)
	}
	namespaceMessage := object_pb.Namespace_builder{
		InstanceName:    *instance,
		ReferenceFormat: object_pb.ReferenceFormat_SHA256_V1,
	}.Build()
	namespace, err := object.NewNamespace(namespaceMessage)
	if err != nil {
		log.Fatal(err)
	}

	// Populate tags.
	pool := buffered.NewObjectPool(
		object.NewLimit(object_pb.Limit_builder{Count: 1e6, SizeBytes: 2e9}.Build()),
		eviction.NewLRUSet[object.LocalReference](),
	)
	objectManager := buffered.NewObjectManager(pool)
	_, privateKey, _ := ed25519.GenerateKey(nil)
	tagUpdater := buffered.NewTagBoundUpdater(pool, privateKey, clock.SystemClock)
	publicKey := *(*[ed25519.PublicKeySize]byte)(privateKey.Public().(ed25519.PublicKey))
	sendCtx, cancelSend := context.WithCancel(ctx)
	sendErr := make(chan error, 1)
	go func() { sendErr <- pool.SendQueuedObjects(sendCtx, dag_pb.NewUploaderClient(conn), namespace) }()
	start := time.Now()
	var roots []buffered.Reference
	for i := range *tagsCount {
		data := fmt.Appendf(nil, "resolvetagload %d %d", *seed, i)
		contents, err := object.SHA256V1ReferenceFormat.NewContents(nil, data)
		if err != nil {
			log.Fatal(err)
		}
		meta, err := objectManager.CaptureCreatedObject(ctx, model_core.CreatedObject[buffered.ReferenceMetadata]{Contents: contents, Monitor: createdObjectMonitor{}})
		if err != nil {
			log.Fatal(err)
		}
		root := objectManager.ReferenceObject(model_core.MetadataEntry[buffered.ReferenceMetadata]{LocalReference: contents.GetLocalReference(), Metadata: meta})
		if err := tagUpdater.UpdateTag(ctx, keyHash(i), root); err != nil {
			log.Fatal(err)
		}
		roots = append(roots, root)
	}
	for _, r := range roots {
		if _, err := buffered.ObjectExporter.ExportReference(ctx, r); err != nil {
			log.Fatal(err)
		}
	}
	if err := pool.FlushTags(ctx); err != nil {
		log.Fatal(err)
	}
	cancelSend()
	if err := <-sendErr; err != nil && status.Code(err) != codes.Canceled {
		log.Fatal(err)
	}
	fmt.Printf("populated %d tags in %v\n", *tagsCount, time.Since(start))

	// Load phase. Calls are issued through the same client as
	// bonanza_builder uses, which validates the signatures of the
	// tags it receives.
	tagResolver := tag_grpc.NewResolver(tag_pb.NewResolverClient(conn))
	var hits, misses, errs atomic.Int64
	var latLock sync.Mutex
	var latencies []time.Duration
	var next atomic.Int64
	resolve := func(hit bool) {
		n := int(next.Add(1))
		i := *tagsCount + n
		if hit {
			i = n % *tagsCount
		}
		t := time.Now()
		_, complete, err := tagResolver.ResolveTag(ctx, namespace, tag.Key{SignaturePublicKey: publicKey, Hash: keyHash(i)}, nil)
		d := time.Since(t)
		switch {
		case err == nil && complete:
			hits.Add(1)
		case status.Code(err) == codes.NotFound:
			misses.Add(1)
		default:
			if errs.Add(1) < 5 {
				log.Print(err)
			}
		}
		latLock.Lock()
		latencies = append(latencies, d)
		latLock.Unlock()
	}

	var wg sync.WaitGroup
	start = time.Now()
	if *concurrency > 0 {
		// Closed loop: a fixed number of calls is in flight.
		for w := range *concurrency {
			rng := rand.New(rand.NewPCG(*seed, uint64(w)+1))
			wg.Add(1)
			go func() {
				defer wg.Done()
				for time.Since(start) < *duration {
					resolve(rng.Float64() < *hitFraction)
				}
			}()
		}
	} else {
		// Open loop: calls are issued at a fixed rate, so that
		// slow responses don't reduce the offered rate.
		rng := rand.New(rand.NewPCG(*seed, 1))
		interval := time.Duration(float64(time.Second) / *rate)
		for n := 0; time.Since(start) < *duration; n++ {
			if d := time.Until(start.Add(time.Duration(n) * interval)); d > 0 {
				time.Sleep(d)
			}
			hit := rng.Float64() < *hitFraction
			wg.Add(1)
			go func() {
				defer wg.Done()
				resolve(hit)
			}()
		}
	}
	wg.Wait()
	elapsed := time.Since(start)
	sort.Slice(latencies, func(i, j int) bool { return latencies[i] < latencies[j] })
	pct := func(p float64) time.Duration { return latencies[min(len(latencies)-1, int(float64(len(latencies))*p))] }
	fmt.Printf("calls=%d rate=%.0f/s hits=%d misses=%d errors=%d\n", len(latencies), float64(len(latencies))/elapsed.Seconds(), hits.Load(), misses.Load(), errs.Load())
	fmt.Printf("latency p50=%v p90=%v p99=%v\n", pct(0.5), pct(0.9), pct(0.99))
}
