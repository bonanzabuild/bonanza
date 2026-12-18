package bar_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	object_pb "bonanza.build/pkg/proto/storage/object"
	"bonanza.build/pkg/storage/object"
	"bonanza.build/pkg/storage/object/bar"

	"github.com/buildbarn/bb-storage/pkg/testutil"
	"github.com/stretchr/testify/require"

	"golang.org/x/sync/semaphore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// mapDownloader is a simple implementation of object.Downloader that is
// backed by a map.
type mapDownloader struct {
	objects map[object.LocalReference]*object.Contents
}

func newMapDownloader() *mapDownloader {
	return &mapDownloader{objects: map[object.LocalReference]*object.Contents{}}
}

func (d *mapDownloader) DownloadObject(ctx context.Context, reference object.LocalReference) (*object.Contents, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if contents, ok := d.objects[reference]; ok {
		return contents, nil
	}
	return nil, status.Error(codes.NotFound, "Object not found")
}

// add an object, taking care of sorting and deduplicating its outgoing
// references.
func (d *mapDownloader) add(payload string, children ...object.LocalReference) object.LocalReference {
	contents := object.MustNewContents(object_pb.ReferenceFormat_SHA256_V1, sortReferences(children), []byte(payload))
	d.objects[contents.LocalReference] = contents
	return contents.LocalReference
}

func sortReferences(references []object.LocalReference) []object.LocalReference {
	unique := map[object.LocalReference]struct{}{}
	for _, r := range references {
		unique[r] = struct{}{}
	}
	var sorted []object.LocalReference
	for len(unique) > 0 {
		var lowest *object.LocalReference
		for r := range unique {
			if lowest == nil || bytes.Compare(r.GetRawReference(), lowest.GetRawReference()) < 0 {
				lowest = &r
			}
		}
		sorted = append(sorted, *lowest)
		delete(unique, *lowest)
	}
	return sorted
}

// referenceWrite is a straightforward sequential implementation of the
// file format, against which the output of Write() is compared.
func referenceWrite(d *mapDownloader, root object.LocalReference) []byte {
	var data []byte
	offsets := map[object.LocalReference]uint64{}
	var references []object.LocalReference
	var visit func(r object.LocalReference)
	visit = func(r object.LocalReference) {
		contents := d.objects[r]
		var children []object.LocalReference
		for i := range contents.GetDegree() {
			children = append(children, contents.GetOutgoingReference(i))
		}
		for len(children) > 0 {
			lowest := 0
			for i := range children {
				if children[i].CompareByHeight(children[lowest]) < 0 {
					lowest = i
				}
			}
			if _, ok := offsets[children[lowest]]; !ok {
				visit(children[lowest])
			}
			children = append(children[:lowest], children[lowest+1:]...)
		}
		offsets[r] = uint64(56 + len(data))
		references = append(references, r)
		data = append(data, contents.GetFullData()...)
	}
	visit(root)

	// The root object is placed last, and is not part of the index.
	references = references[:len(references)-1]

	out := []byte("BAR\x01\x01\x00\x00\x00")
	out = binary.LittleEndian.AppendUint64(out, uint64(len(references)))
	out = append(out, root.GetRawReference()...)
	out = append(out, data...)
	for _, r := range sortReferences(references) {
		out = append(out, r.GetRawReference()...)
		out = binary.LittleEndian.AppendUint64(out, offsets[r])
	}
	return out
}

func writeToBytes(t *testing.T, d object.Downloader[object.LocalReference], root object.LocalReference, limit object.Limit, concurrency int64) ([]byte, error) {
	path := filepath.Join(t.TempDir(), "archive.bar")
	f, err := os.Create(path)
	require.NoError(t, err)
	defer f.Close()
	writeErr := bar.Write(t.Context(), f, d, root, limit, semaphore.NewWeighted(concurrency))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	return data, writeErr
}

func TestWrite(t *testing.T) {
	t.Run("SingleLeaf", func(t *testing.T) {
		d := newMapDownloader()
		root := d.add("Hello")
		data, err := writeToBytes(t, d, root, object.Unlimited, 1)
		require.NoError(t, err)

		expected := []byte("BAR\x01\x01\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00\x00")
		expected = append(expected, root.GetRawReference()...)
		expected = append(expected, "Hello"...)
		require.Equal(t, expected, data)
	})

	t.Run("SharedChild", func(t *testing.T) {
		// Objects must be stored after all of their children,
		// even if these are shared.
		d := newMapDownloader()
		x := d.add("x")
		a := d.add("a", x)
		c := d.add("cc", x)
		b := d.add("b", c)
		root := d.add("root", a, b)
		data, err := writeToBytes(t, d, root, object.Unlimited, 10)
		require.NoError(t, err)

		var expected []byte
		for _, r := range []object.LocalReference{x, a, c, b, root} {
			expected = append(expected, d.objects[r].GetFullData()...)
		}
		require.Equal(t, expected, data[56:][:len(expected)])
		require.Len(t, data, 56+len(expected)+4*48)
	})

	t.Run("SameDataDifferentDegree", func(t *testing.T) {
		// If the same data is referenced both as a leaf and as
		// a parent, it should be stored twice.
		d := newMapDownloader()
		x := d.add("x")
		parent := d.add("p", x)
		leaf := d.add(string(d.objects[parent].GetFullData()))
		require.Equal(t, parent.Flatten(), leaf.Flatten())
		root := d.add("root", parent, leaf)
		data, err := writeToBytes(t, d, root, object.Unlimited, 10)
		require.NoError(t, err)
		require.Equal(t, referenceWrite(d, root), data)
		require.Equal(t, uint64(3), binary.LittleEndian.Uint64(data[8:]))
	})

	t.Run("MissingObject", func(t *testing.T) {
		for _, missing := range []string{"Leaf", "Parent"} {
			t.Run(missing, func(t *testing.T) {
				d := newMapDownloader()
				leaf := d.add("leaf")
				parent := d.add("parent", leaf)
				root := d.add("root", parent)
				reference := leaf
				if missing == "Parent" {
					reference = parent
				}
				delete(d.objects, reference)
				data, err := writeToBytes(t, d, root, object.Unlimited, 10)
				testutil.RequireEqualStatus(t, status.Errorf(codes.NotFound, "Failed to download object with reference %s: Object not found", reference), err)

				// The incomplete file should not be
				// recognized as being an archive.
				_, err = bar.NewReader(bytes.NewReader(data), int64(len(data)))
				require.Error(t, err)
			})
		}
	})

	t.Run("LimitExceeded", func(t *testing.T) {
		d := newMapDownloader()
		root := d.add("root", d.add("parent", d.add("leaf")))
		_, err := writeToBytes(t, d, root, object.NewLimit(object_pb.Limit_builder{Count: 1, SizeBytes: 1 << 20}.Build()), 10)
		testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Height or maximum total parents size of the root object exceeds the configured limit"), err)
	})

	t.Run("Random", func(t *testing.T) {
		// The limit and concurrency should not have any effect
		// on the output.
		for seed := range uint64(50) {
			t.Run(fmt.Sprintf("Seed%d", seed), func(t *testing.T) {
				r := rand.New(rand.NewPCG(seed, 0))
				d := newMapDownloader()
				all := []object.LocalReference{d.add("first")}
				for i := range 200 {
					var children []object.LocalReference
					if r.IntN(3) > 0 {
						for range r.IntN(8) {
							// Favor recent objects, so that
							// graphs are sufficiently high.
							children = append(children, all[len(all)-1-r.IntN(min(len(all), 20))])
						}
					}
					all = append(all, d.add(fmt.Sprintf("%d%s", i, bytes.Repeat([]byte("a"), r.IntN(100))), children...))
				}
				root := d.add("root", all[150:]...)
				expected := referenceWrite(d, root)

				// The smallest limit with which the DAG
				// can be traversed, and ones that permit
				// increasing amounts of prefetching.
				minimumSizeBytes := uint64(root.GetMaximumTotalParentsSizeBytes(true))
				for _, limit := range []object.Limit{
					object.NewLimit(object_pb.Limit_builder{Count: uint32(root.GetHeight()), SizeBytes: minimumSizeBytes}.Build()),
					object.NewLimit(object_pb.Limit_builder{Count: uint32(root.GetHeight()) + 1, SizeBytes: 2 * minimumSizeBytes}.Build()),
					object.NewLimit(object_pb.Limit_builder{Count: uint32(root.GetHeight()) + 10, SizeBytes: 2 * minimumSizeBytes}.Build()),
					object.NewLimit(object_pb.Limit_builder{Count: 1000, SizeBytes: minimumSizeBytes + 500}.Build()),
					object.Unlimited,
				} {
					for _, concurrency := range []int64{1, 10} {
						data, err := writeToBytes(t, d, root, limit, concurrency)
						require.NoError(t, err)
						require.Equal(t, expected, data)
					}
				}

				reader, err := bar.NewReader(bytes.NewReader(expected), int64(len(expected)))
				require.NoError(t, err)
				data, err := writeToBytes(t, reader, reader.GetRootReference(), object.Unlimited, 10)
				require.NoError(t, err)
				require.Equal(t, expected, data)
			})
		}
	})
}

// slowDownloader is a decorator for object.Downloader that adds latency
// to every request, and tracks the number of requests.
type slowDownloader struct {
	object.Downloader[object.LocalReference]
	latency        time.Duration
	downloadsCount atomic.Int64
}

func (d *slowDownloader) DownloadObject(ctx context.Context, reference object.LocalReference) (*object.Contents, error) {
	d.downloadsCount.Add(1)
	select {
	case <-time.After(d.latency):
		return d.Downloader.DownloadObject(ctx, reference)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestWriteLatency(t *testing.T) {
	// Create a tree in which every parent has four children. It has
	// 1365 parents, of which 341 have children that are parents.
	d := newMapDownloader()
	var level []object.LocalReference
	for i := range 4096 {
		level = append(level, d.add(fmt.Sprintf("leaf %d", i)))
	}
	for len(level) > 1 {
		var nextLevel []object.LocalReference
		for children := range slices.Chunk(level, 4) {
			nextLevel = append(nextLevel, d.add("parent", children...))
		}
		level = nextLevel
	}
	root := level[0]
	expected := referenceWrite(d, root)

	for name, testCase := range map[string]struct {
		maximumParentsCount   uint32
		maximumDuration       time.Duration
		maximumDownloadsCount int64
	}{
		// If there is enough capacity, the time needed should be
		// proportional to the height of the tree.
		"Ample": {
			maximumParentsCount:   10000,
			maximumDuration:       100 * time.Millisecond,
			maximumDownloadsCount: 4096 + 1365,
		},
		// If capacity is constrained, parents that are needed
		// first should be given priority. This may cause some
		// parents to be downloaded repeatedly.
		"Constrained": {
			maximumParentsCount:   100,
			maximumDuration:       time.Second,
			maximumDownloadsCount: 4096 + 2*1365,
		},
		// Only permit a single path to be held in memory.
		"Minimal": {
			maximumParentsCount:   6,
			maximumDuration:       14 * time.Second,
			maximumDownloadsCount: 4096 + 1365,
		},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				slow := &slowDownloader{Downloader: d, latency: 10 * time.Millisecond}
				start := time.Now()
				data, err := writeToBytes(
					t,
					slow,
					root,
					object.NewLimit(object_pb.Limit_builder{
						Count:     testCase.maximumParentsCount,
						SizeBytes: 1 << 30,
					}.Build()),
					10000,
				)
				require.NoError(t, err)
				require.Equal(t, expected, data)
				duration, downloadsCount := time.Since(start), slow.downloadsCount.Load()
				t.Logf("Duration %s, downloads %d", duration, downloadsCount)
				require.LessOrEqual(t, duration, testCase.maximumDuration)
				require.LessOrEqual(t, downloadsCount, testCase.maximumDownloadsCount)
			})
		})
	}
}

// randomLatencyDownloader is a decorator for object.Downloader that
// causes downloads to complete in a random order.
type randomLatencyDownloader struct {
	object.Downloader[object.LocalReference]
}

func (d *randomLatencyDownloader) DownloadObject(ctx context.Context, reference object.LocalReference) (*object.Contents, error) {
	select {
	case <-time.After(time.Duration(rand.IntN(1000)) * time.Microsecond):
		return d.Downloader.DownloadObject(ctx, reference)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestWriteRandomLatency(t *testing.T) {
	// Stress test prefetching of parents, by using graphs that
	// mostly consist of parents of varying sizes that are shared,
	// and limits that cause downloads to be canceled frequently.
	for seed := range uint64(15) {
		t.Run(fmt.Sprintf("Seed%d", seed), func(t *testing.T) {
			r := rand.New(rand.NewPCG(seed, 1))
			d := newMapDownloader()
			all := []object.LocalReference{d.add("first")}
			for i := range 300 {
				var children []object.LocalReference
				for range 1 + r.IntN(6) {
					children = append(children, all[len(all)-1-r.IntN(min(len(all), 60))])
				}
				all = append(all, d.add(fmt.Sprintf("%d%s", i, bytes.Repeat([]byte("a"), r.IntN(1000))), children...))
			}
			root := d.add("root", all[200:]...)
			expected := referenceWrite(d, root)

			for _, extraCount := range []uint32{0, 1, 2, 5, 20} {
				for _, extraSizeBytes := range []uint64{500, 2000, 20000} {
					synctest.Test(t, func(t *testing.T) {
						data, err := writeToBytes(
							t,
							&randomLatencyDownloader{Downloader: d},
							root,
							object.NewLimit(object_pb.Limit_builder{
								Count:     uint32(root.GetHeight()) + extraCount,
								SizeBytes: uint64(root.GetMaximumTotalParentsSizeBytes(true)) + extraSizeBytes,
							}.Build()),
							1+r.Int64N(20),
						)
						require.NoError(t, err)
						require.Equal(t, expected, data)
					})
				}
			}
		})
	}
}

func TestReader(t *testing.T) {
	d := newMapDownloader()
	leaf1, leaf2 := d.add("leaf1"), d.add("leaf2")
	// Let objects be exactly as large as index entries, so that
	// truncating the file causes index entries to remain aligned.
	parent := d.add("12345678", leaf1)
	root := d.add("12345678", parent)
	valid := referenceWrite(d, root)

	t.Run("Success", func(t *testing.T) {
		reader, err := bar.NewReader(bytes.NewReader(valid), int64(len(valid)))
		require.NoError(t, err)
		require.Equal(t, root, reader.GetRootReference())
		for _, reference := range []object.LocalReference{leaf1, parent, root} {
			contents, err := reader.DownloadObject(t.Context(), reference)
			require.NoError(t, err)
			require.Equal(t, d.objects[reference].GetFullData(), contents.GetFullData())
		}

		_, err = reader.DownloadObject(t.Context(), leaf2)
		testutil.RequireEqualStatus(t, status.Errorf(codes.NotFound, "Object with reference %s is not present in the archive", leaf2), err)
	})

	t.Run("Truncated", func(t *testing.T) {
		for sizeBytes := range valid {
			_, err := bar.NewReader(bytes.NewReader(valid[:sizeBytes]), int64(sizeBytes))
			require.Error(t, err, "Size %d", sizeBytes)
		}
	})

	t.Run("TrailingData", func(t *testing.T) {
		for i := 1; i < 200; i++ {
			data := append(bytes.Clone(valid), make([]byte, i)...)
			_, err := bar.NewReader(bytes.NewReader(data), int64(len(data)))
			require.Error(t, err, "Trailing bytes %d", i)
		}
	})

	t.Run("UnsupportedHeader", func(t *testing.T) {
		badVersion := bytes.Clone(valid)
		badVersion[3] = 2
		_, err := bar.NewReader(bytes.NewReader(badVersion), int64(len(badVersion)))
		testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "File does not start with the magic of a supported version of the Bonanza Archive format, or was not written completely"), err)

		badReferenceFormat := bytes.Clone(valid)
		badReferenceFormat[4] = 2
		_, err = bar.NewReader(bytes.NewReader(badReferenceFormat), int64(len(badReferenceFormat)))
		testutil.RequireEqualStatus(t, status.Error(codes.InvalidArgument, "Invalid reference format: This implementation only supports reference format SHA256_V1"), err)

		badIndexEntryCount := bytes.Clone(valid)
		badIndexEntryCount[15] = 0xff
		_, err = bar.NewReader(bytes.NewReader(badIndexEntryCount), int64(len(badIndexEntryCount)))
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	})

	t.Run("CorruptedObject", func(t *testing.T) {
		data := bytes.Clone(valid)
		data[56] ^= 1
		reader, err := bar.NewReader(bytes.NewReader(data), int64(len(data)))
		require.NoError(t, err)
		_, err = reader.DownloadObject(t.Context(), leaf1)
		require.Equal(t, codes.DataLoss, status.Code(err))
	})

	t.Run("CorruptedRoot", func(t *testing.T) {
		data := bytes.Clone(valid)
		data[len(data)-2*48-1] ^= 1
		_, err := bar.NewReader(bytes.NewReader(data), int64(len(data)))
		require.Equal(t, codes.DataLoss, status.Code(err))
	})

	t.Run("LeafRoot", func(t *testing.T) {
		// If the root is the only object, the archive consists
		// of just the header and the contents of the root.
		data := referenceWrite(d, leaf1)
		require.Len(t, data, 56+len("leaf1"))
		reader, err := bar.NewReader(bytes.NewReader(data), int64(len(data)))
		require.NoError(t, err)
		contents, err := reader.DownloadObject(t.Context(), leaf1)
		require.NoError(t, err)
		require.Equal(t, d.objects[leaf1].GetFullData(), contents.GetFullData())

		_, err = reader.DownloadObject(t.Context(), leaf2)
		require.Equal(t, codes.NotFound, status.Code(err))
	})

	t.Run("CorruptedOffset", func(t *testing.T) {
		data := bytes.Clone(valid)
		for i, reference := range sortReferences([]object.LocalReference{leaf1, parent}) {
			if reference == leaf1 {
				data[len(data)-(2-i)*48+47] = 0xff
			}
		}
		reader, err := bar.NewReader(bytes.NewReader(data), int64(len(data)))
		require.NoError(t, err)
		_, err = reader.DownloadObject(t.Context(), leaf1)
		require.Equal(t, codes.DataLoss, status.Code(err))
	})
}
