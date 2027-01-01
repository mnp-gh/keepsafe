package telegram

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/uploader"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"obsignet/internal/storage"
	"obsignet/internal/storage/storagetest"
)

// fakeTelegram answers the calls a channel makes, holding one channel's
// messages in memory. It fails the test on a precise read that breaks
// upload.getFile's rules, and can make a file reference expire.
type fakeTelegram struct {
	t *testing.T

	mu       sync.Mutex
	parts    map[int64]map[int][]byte // uploaded file parts, by file ID then part
	messages map[int]*tg.Message
	data     map[int64][]byte // document contents, by document ID
	lastID   int
	// expire makes the next n getFiles of a document fail with
	// FILE_REFERENCE_EXPIRED, each giving it a new reference.
	expire        map[int64]int
	getMessages   int
	deleteBatches []int
	// reading counts getFiles in flight, and mostReading the most at once
	// (#472); each takes a moment, as a round trip would.
	reading, mostReading atomic.Int32
}

func newFake(t *testing.T) (*fakeTelegram, *channel) {
	fake := &fakeTelegram{t: t, parts: map[int64]map[int][]byte{}, messages: map[int]*tg.Message{}, data: map[int64][]byte{}, expire: map[int64]int{}}
	// The notice Telegram posts when a channel is created.
	fake.lastID = 1
	fake.messages[1] = &tg.Message{ID: 1, PeerID: &tg.PeerChannel{ChannelID: 1}, Message: "channel created"}
	api := tg.NewClient(fake)
	return fake, &channel{api: api, uploader: uploader.NewUploader(api), input: &tg.InputChannel{ChannelID: 1}, documents: map[int]*tg.Document{}}
}

func (fake *fakeTelegram) Invoke(_ context.Context, input bin.Encoder, output bin.Decoder) error {
	if _, ok := input.(*tg.UploadGetFileRequest); ok {
		now := fake.reading.Add(1)
		defer fake.reading.Add(-1)
		for most := fake.mostReading.Load(); now > most && !fake.mostReading.CompareAndSwap(most, now); most = fake.mostReading.Load() {
		}
		time.Sleep(5 * time.Millisecond)
	}
	fake.mu.Lock()
	defer fake.mu.Unlock()
	var answer bin.Encoder
	switch request := input.(type) {
	case *tg.UploadSaveFilePartRequest:
		fake.savePart(request.FileID, request.FilePart, request.Bytes)
		answer = &tg.BoolTrue{}
	case *tg.UploadSaveBigFilePartRequest:
		fake.savePart(request.FileID, request.FilePart, request.Bytes)
		answer = &tg.BoolTrue{}
	case *tg.MessagesSendMediaRequest:
		media := request.Media.(*tg.InputMediaUploadedDocument)
		file := media.File.(*tg.InputFile)
		var body []byte
		for part := range file.Parts {
			body = append(body, fake.parts[file.ID][part]...)
		}
		delete(fake.parts, file.ID)
		fake.lastID++
		document := &tg.Document{ID: int64(fake.lastID) * 10, AccessHash: 7, FileReference: []byte("ref"), Size: int64(len(body)), Attributes: media.Attributes}
		fake.data[document.ID] = body
		fake.messages[fake.lastID] = &tg.Message{ID: fake.lastID, PeerID: &tg.PeerChannel{ChannelID: 1}, Date: 1700000000, Media: &tg.MessageMediaDocument{Document: document}}
		answer = &tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateMessageID{ID: fake.lastID, RandomID: request.RandomID}}}
	case *tg.ChannelsGetMessagesRequest:
		fake.getMessages++
		id := request.ID[0].(*tg.InputMessageID).ID
		found := []tg.MessageClass{&tg.MessageEmpty{ID: id}}
		if message := fake.messages[id]; message != nil {
			found = []tg.MessageClass{message}
		}
		answer = &tg.MessagesChannelMessages{Messages: found}
	case *tg.UploadGetFileRequest:
		return fake.getFile(request, output)
	case *tg.ChannelsDeleteMessagesRequest:
		if len(request.ID) > deleteBatch {
			return tgerr.New(400, "MESSAGE_IDS_TOO_MANY")
		}
		fake.deleteBatches = append(fake.deleteBatches, len(request.ID))
		for _, id := range request.ID {
			delete(fake.messages, id)
		}
		answer = &tg.MessagesAffectedMessages{}
	case *tg.MessagesGetHistoryRequest:
		// Newest first, below OffsetID, at most Limit, as Telegram pages.
		var page []tg.MessageClass
		for id := fake.lastID; id > 0 && len(page) < request.Limit; id-- {
			if message := fake.messages[id]; message != nil && (request.OffsetID == 0 || id < request.OffsetID) {
				page = append(page, message)
			}
		}
		answer = &tg.MessagesChannelMessages{Messages: page, Count: len(fake.messages)}
	default:
		fake.t.Fatalf("unexpected call %T", input)
	}
	return reply(output, answer)
}

func reply(output bin.Decoder, answer bin.Encoder) error {
	var buffer bin.Buffer
	if err := answer.Encode(&buffer); err != nil {
		return err
	}
	return output.Decode(&buffer)
}

func (fake *fakeTelegram) savePart(fileID int64, part int, data []byte) {
	if fake.parts[fileID] == nil {
		fake.parts[fileID] = map[int][]byte{}
	}
	fake.parts[fileID][part] = slices.Clone(data)
}

func (fake *fakeTelegram) getFile(request *tg.UploadGetFileRequest, output bin.Decoder) error {
	location := request.Location.(*tg.InputDocumentFileLocation)
	if !request.Precise || request.Offset%readAlign != 0 || request.Limit%readAlign != 0 || request.Limit <= 0 ||
		request.Offset/readWindow != (request.Offset+int64(request.Limit)-1)/readWindow {
		fake.t.Errorf("getFile offset %d limit %d breaks the precise rules", request.Offset, request.Limit)
		return tgerr.New(400, "LIMIT_INVALID")
	}
	if fake.expire[location.ID] > 0 {
		fake.expire[location.ID]--
		fake.setReference(location.ID, []byte(fmt.Sprint("ref-", fake.expire[location.ID])))
		return tgerr.New(400, "FILE_REFERENCE_EXPIRED")
	}
	if !bytes.Equal(location.FileReference, fake.reference(location.ID)) {
		return tgerr.New(400, "FILE_REFERENCE_INVALID")
	}
	body := fake.data[location.ID]
	start := min(request.Offset, int64(len(body)))
	end := min(request.Offset+int64(request.Limit), int64(len(body)))
	return reply(output, &tg.UploadFile{Type: &tg.StorageFileUnknown{}, Bytes: body[start:end]})
}

func (fake *fakeTelegram) document(id int64) *tg.Document {
	for _, message := range fake.messages {
		if document := documentOf(message); document != nil && document.ID == id {
			return document
		}
	}
	return nil
}

func (fake *fakeTelegram) reference(id int64) []byte { return fake.document(id).FileReference }

// setReference replaces the stored message's document, so a channel still
// holding the old one keeps the stale reference.
func (fake *fakeTelegram) setReference(id int64, reference []byte) {
	for _, message := range fake.messages {
		if document := documentOf(message); document != nil && document.ID == id {
			changed := *document
			changed.FileReference = reference
			message.Media = &tg.MessageMediaDocument{Document: &changed}
		}
	}
}

func randomBytes(n int) []byte {
	data := make([]byte, n)
	rand.Read(data)
	return data
}

func put(t *testing.T, store *channel, name string, data []byte) string {
	t.Helper()
	ref, err := store.Put(t.Context(), name, bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("Put %s: %v", name, err)
	}
	return ref
}

func TestPutListGet(t *testing.T) {
	_, store := newFake(t)
	big := randomBytes(2*readWindow + 12345) // several upload parts and read windows
	small := []byte("journal record")
	bigRef := put(t, store, "chunk-1", big)
	smallRef := put(t, store, "journal-1", small)

	list, err := store.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	// Newest first; the creation notice is skipped.
	if len(list) != 2 || list[0].Ref != smallRef || list[1].Ref != bigRef {
		t.Fatalf("List = %+v, want %s then %s", list, smallRef, bigRef)
	}
	if list[1].Name != "chunk-1" || list[1].Size != int64(len(big)) || list[1].Created.Unix() != 1700000000 {
		t.Errorf("List entry = %+v", list[1])
	}

	for ref, want := range map[string][]byte{bigRef: big, smallRef: small} {
		got, err := store.Get(t.Context(), ref, 0, int64(len(want)))
		if err != nil || !bytes.Equal(got, want) {
			t.Errorf("Get %s: %d bytes, %v; want %d bytes", ref, len(got), err, len(want))
		}
	}
}

func TestGetRanges(t *testing.T) {
	_, store := newFake(t)
	data := randomBytes(3*readWindow + 777)
	ref := put(t, store, "chunk", data)
	size := int64(len(data))
	for _, r := range [][2]int64{
		{0, 1},
		{1, readAlign},                      // unaligned start and end
		{readAlign - 1, 2},                  // across a KiB boundary
		{readWindow - 3, 6},                 // across a window edge
		{readWindow - 1000, readWindow + 2}, // spans three windows
		{2*readWindow + 5, readWindow},      // into the unaligned tail
		{size - 5, 5},                       // the very end
		{0, size},
	} {
		got, err := store.Get(t.Context(), ref, r[0], r[1])
		if err != nil || !bytes.Equal(got, data[r[0]:r[0]+r[1]]) {
			t.Errorf("Get offset %d length %d: %d bytes, %v", r[0], r[1], len(got), err)
		}
	}
	if _, err := store.Get(t.Context(), ref, size-2, 5); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("Get past the end: %v, want io.ErrUnexpectedEOF", err)
	}
}

// A read's windows are fetched a few at once, not one after another (#472).
func TestGetFetchesWindowsAtOnce(t *testing.T) {
	fake, store := newFake(t)
	data := randomBytes(8*readWindow + 100)
	ref := put(t, store, "chunk", data)
	got, err := store.Get(t.Context(), ref, 0, int64(len(data)))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("Get: %d bytes, %v", len(got), err)
	}
	if most := fake.mostReading.Load(); most != readsAtOnce {
		t.Errorf("%d windows at once, want %d", most, readsAtOnce)
	}
}

// File references expire; a read looks the message up again once, then
// fails rather than loop.
func TestGetRefreshesAnExpiredReference(t *testing.T) {
	fake, store := newFake(t)
	data := randomBytes(5000)
	ref := put(t, store, "chunk", data)
	if _, err := store.Get(t.Context(), ref, 0, 10); err != nil { // caches the document
		t.Fatal(err)
	}
	id, _ := strconv.Atoi(ref)
	documentID := store.documents[id].ID

	fake.expire[documentID] = 1
	got, err := store.Get(t.Context(), ref, 100, 200)
	if err != nil || !bytes.Equal(got, data[100:300]) {
		t.Fatalf("Get after expiry: %v", err)
	}
	if fake.getMessages != 2 {
		t.Errorf("looked the message up %d times, want 2", fake.getMessages)
	}

	// A reference that stays bad fails after one refresh.
	fake.expire[documentID] = 2
	if _, err := store.Get(t.Context(), ref, 0, 10); err == nil {
		t.Error("Get succeeded with a reference that never works")
	}
	if fake.getMessages != 3 {
		t.Errorf("looked the message up %d times in all, want 3", fake.getMessages)
	}
}

func TestGetMissing(t *testing.T) {
	_, store := newFake(t)
	for _, ref := range []string{"999", "1", "not-a-number"} { // 1 is the creation notice
		if _, err := store.Get(t.Context(), ref, 0, 1); !errors.Is(err, storage.ErrNotFound) {
			t.Errorf("Get %q: %v, want ErrNotFound", ref, err)
		}
	}
}

func TestDeleteInBatches(t *testing.T) {
	fake, store := newFake(t)
	var refs []string
	for i := range 250 {
		refs = append(refs, put(t, store, fmt.Sprint("o", i), []byte{byte(i)}))
	}
	if _, err := store.Get(t.Context(), refs[0], 0, 1); err != nil { // caches its document
		t.Fatal(err)
	}
	if err := store.Delete(t.Context(), refs...); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fake.deleteBatches, []int{100, 100, 50}) {
		t.Errorf("delete batches = %v, want [100 100 50]", fake.deleteBatches)
	}
	if list, err := store.List(t.Context()); err != nil || len(list) != 0 {
		t.Errorf("List after Delete = %v, %v", list, err)
	}
	if _, err := store.Get(t.Context(), refs[0], 0, 1); !errors.Is(err, storage.ErrNotFound) {
		t.Errorf("Get a deleted object: %v, want ErrNotFound", err)
	}
	if err := store.Delete(t.Context(), "x"); err != nil {
		t.Errorf("Delete of a ref that isn't a message ID = %v, want it ignored", err)
	}
}

func TestGetOutsideTheObject(t *testing.T) {
	_, store := newFake(t)
	ref := put(t, store, "object", []byte("0123456789"))
	for _, read := range []struct{ offset, length int64 }{{9, 2}, {0, 11}, {10, 1}, {20, 5}, {-1, 2}, {2, -1}} {
		if data, err := store.Get(t.Context(), ref, read.offset, read.length); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("Get [%d, +%d) = %q, %v; want io.ErrUnexpectedEOF", read.offset, read.length, data, err)
		}
	}
}

func TestSentMessageID(t *testing.T) {
	for _, tc := range []struct {
		updates tg.UpdatesClass
		want    int
	}{
		{&tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateMessageID{ID: 5}}}, 5},
		{&tg.Updates{Updates: []tg.UpdateClass{&tg.UpdateNewChannelMessage{Message: &tg.Message{ID: 6}}}}, 6},
		{&tg.Updates{}, 0},
		{&tg.UpdatesTooLong{}, 0},
	} {
		got, err := sentMessageID(tc.updates)
		if got != tc.want || (err == nil) != (tc.want != 0) {
			t.Errorf("sentMessageID(%T) = %d, %v; want %d", tc.updates, got, err, tc.want)
		}
	}
}

func TestStoreKeepsTheContract(t *testing.T) {
	storagetest.TestStore(t, func(t *testing.T) storage.Store {
		_, store := newFake(t)
		return store
	})
}
