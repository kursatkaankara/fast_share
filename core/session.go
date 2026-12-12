package core

import (
	"bufio"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"
)

type textMsg struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type beginMsg struct {
	Tid  uint32 `json:"tid"`
	Name string `json:"name"`
	Rel  string `json:"rel,omitempty"`
	Size int64  `json:"size"`
}

type endMsg struct {
	Tid  uint32 `json:"tid"`
	Size int64  `json:"size"`
}

type ackMsg struct {
	Tid   uint32 `json:"tid"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// stopMsg cancels a transfer. Side tells whose transfer id Tid is from the
// perspective of the sender of this frame: "sender" means the frame's sender
// is sending the file, "receiver" means it is receiving it.
type stopMsg struct {
	Tid    uint32 `json:"tid"`
	Side   string `json:"side"`
	Reason string `json:"reason,omitempty"`
}

var errTextTooLong = errors.New("metin çok uzun (en fazla 1 MB)")

const (
	maxTextLen       = 1 << 20
	readIdleTimeout  = 45 * time.Second
	writeTimeout     = 60 * time.Second
	pingInterval     = 10 * time.Second
	progressInterval = 250 * time.Millisecond
)

type session struct {
	n      *Node
	raw    rawConn
	search *search // the search that produced this session (code & keys)
	seq    uint32

	pmu  sync.Mutex
	peer PeerInfo

	wmu  sync.Mutex
	ctrl chan []byte
	done chan struct{}
	once sync.Once

	mu  sync.Mutex
	out map[uint32]*outTransfer
	in  map[uint32]*inTransfer
}

type inTransfer struct {
	mu      sync.Mutex
	info    TransferInfo
	tid     uint32
	w       FileWriter
	aborted bool
	rate    rate
	last    time.Time
}

type outTransfer struct {
	info       TransferInfo
	tid        uint32
	ack        chan ackMsg
	stop       chan struct{}
	stopOnce   sync.Once
	remoteStop chan string
}

func newSession(n *Node, raw rawConn, peer PeerInfo, s *search) *session {
	return &session{
		n:      n,
		raw:    raw,
		search: s,
		seq:    n.sessCounter.Add(1),
		peer:   peer,
		ctrl:   make(chan []byte, 1024),
		done:   make(chan struct{}),
		out:    map[uint32]*outTransfer{},
		in:     map[uint32]*inTransfer{},
	}
}

func (s *session) peerInfo() PeerInfo {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	return s.peer
}

var errBye = errors.New("peer closed the session")

func (s *session) run() {
	go s.writerLoop()
	go s.pingLoop()
	err := s.readLoop()
	if isPeerBye(err) {
		s.shutdown(endPeerBye, err)
	} else {
		s.shutdown(endError, err)
	}
}

// byeCloser is implemented by connections that can signal a deliberate
// disconnect when closing (QUIC).
type byeCloser interface{ closeBye() error }

func (s *session) shutdown(reason endReason, err error) {
	s.once.Do(func() {
		close(s.done)
		if bc, ok := s.raw.(byeCloser); ok && reason == endLocal {
			_ = bc.closeBye()
		} else {
			s.raw.Close()
		}
		s.mu.Lock()
		ins := s.in
		s.in = map[uint32]*inTransfer{}
		s.mu.Unlock()
		for _, it := range ins {
			it.mu.Lock()
			if !it.aborted {
				it.aborted = true
				it.w.Abort()
				it.info.Status, it.info.Error = TransferFailed, "Bağlantı koptu"
				info := it.info
				it.mu.Unlock()
				s.n.emit(Event{Type: "transfer", Transfer: &info})
				continue
			}
			it.mu.Unlock()
		}
		s.n.onSessionEnd(s, reason, err)
	})
}

// closeLocal ends the session at the user's request, telling the peer.
//
// A file sender may hold the write lock for a long time while the peer is
// not reading (slow or broken link, up to writeTimeout). The bye frame is
// only sent if the lock becomes free soon; closing the connection in
// shutdown unblocks such a writer, so Stop never hangs.
func (s *session) closeLocal() {
	if s.lockWrite(2 * time.Second) {
		_ = s.raw.SetWriteDeadline(time.Now().Add(time.Second))
		_ = writeFrame(s.raw, frBye, nil)
		s.wmu.Unlock()
	}
	s.shutdown(endLocal, nil)
}

// lockWrite acquires wmu, waiting at most d. It reports whether the lock is
// now held by the caller.
func (s *session) lockWrite(d time.Duration) bool {
	if s.wmu.TryLock() {
		return true
	}
	var (
		mu        sync.Mutex
		abandoned bool
	)
	got := make(chan struct{}, 1)
	go func() {
		s.wmu.Lock()
		mu.Lock()
		defer mu.Unlock()
		if abandoned {
			s.wmu.Unlock()
			return
		}
		got <- struct{}{}
	}()
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-got:
		return true
	case <-t.C:
	}
	mu.Lock()
	defer mu.Unlock()
	abandoned = true
	select {
	case <-got: // acquired just after the timeout
		return true
	default:
		return false
	}
}

// write sends one frame directly (used by the API and file senders).
func (s *session) write(typ byte, payload []byte) error {
	buf := make([]byte, frameHeader+len(payload))
	buf[0] = typ
	binary.BigEndian.PutUint32(buf[1:], uint32(len(payload)))
	copy(buf[frameHeader:], payload)
	return s.writeRaw(buf)
}

func (s *session) writeJSON(typ byte, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.write(typ, b)
}

func (s *session) writeRaw(frame []byte) error {
	select {
	case <-s.done:
		return errors.New("bağlantı kapalı")
	default:
	}
	s.wmu.Lock()
	_ = s.raw.SetWriteDeadline(time.Now().Add(writeTimeout))
	_, err := s.raw.Write(frame)
	s.wmu.Unlock()
	if err != nil {
		go s.shutdown(endError, err)
	}
	return err
}

// queue schedules a control frame from the reader goroutine. The reader must
// never block on a socket write, otherwise two peers writing large files to
// each other could deadlock.
func (s *session) queue(typ byte, v any) {
	var payload []byte
	if v != nil {
		payload, _ = json.Marshal(v)
	}
	buf := make([]byte, frameHeader+len(payload))
	buf[0] = typ
	binary.BigEndian.PutUint32(buf[1:], uint32(len(payload)))
	copy(buf[frameHeader:], payload)
	select {
	case s.ctrl <- buf:
	case <-s.done:
	}
}

func (s *session) writerLoop() {
	for {
		select {
		case <-s.done:
			return
		case f := <-s.ctrl:
			if s.writeRaw(f) != nil {
				return
			}
		}
	}
}

func (s *session) pingLoop() {
	t := time.NewTicker(pingInterval)
	defer t.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-t.C:
			select {
			case s.ctrl <- []byte{frPing, 0, 0, 0, 0}:
			default:
			}
		}
	}
}

func (s *session) sendInfoUpdate() {
	select {
	case <-s.done:
	default:
		s.queue(frInfoUpd, s.n.myInfo())
	}
}

func (s *session) readLoop() error {
	br := bufio.NewReaderSize(s.raw, 512<<10)
	buf := make([]byte, 0, maxFrame)
	for {
		_ = s.raw.SetReadDeadline(time.Now().Add(readIdleTimeout))
		t, p, err := readFrame(br, buf)
		if err != nil {
			return err
		}
		if cap(p) > cap(buf) {
			buf = p[:0]
		}
		switch t {
		case frPing:
			s.queue(frPong, nil)
		case frPong:
		case frBye:
			return errBye
		case frText:
			var m textMsg
			if json.Unmarshal(p, &m) == nil {
				// The peer numbers its texts from 1 each time it starts;
				// the session number keeps ids unique in the UI history.
				id := fmt.Sprintf("r%d-%s", s.seq, m.ID)
				s.n.emit(Event{Type: "text", Text: &TextInfo{ID: id, Dir: "in", Text: m.Text, Time: nowMillis()}})
			}
		case frInfoUpd:
			var pi PeerInfo
			if json.Unmarshal(p, &pi) == nil && pi.Instance == s.peerInfo().Instance {
				s.pmu.Lock()
				s.peer = pi
				s.pmu.Unlock()
				s.n.emitState()
			}
		case frFileBegin:
			var m beginMsg
			if json.Unmarshal(p, &m) == nil {
				s.onBegin(m)
			}
		case frFileData:
			if len(p) >= 4 {
				s.onData(binary.BigEndian.Uint32(p), p[4:])
			}
		case frFileEnd:
			var m endMsg
			if json.Unmarshal(p, &m) == nil {
				s.onEnd(m)
			}
		case frFileAck:
			var m ackMsg
			if json.Unmarshal(p, &m) == nil {
				s.mu.Lock()
				ot := s.out[m.Tid]
				s.mu.Unlock()
				if ot != nil {
					select {
					case ot.ack <- m:
					default:
					}
				}
			}
		case frFileStop:
			var m stopMsg
			if json.Unmarshal(p, &m) == nil {
				s.onStop(m)
			}
		default:
			// Unknown frame types are ignored for forward compatibility.
		}
	}
}

// ---- receiving -----------------------------------------------------------

func (s *session) onBegin(m beginMsg) {
	name := SanitizeName(m.Name)
	rel := SanitizeRelPath(m.Rel)
	it := &inTransfer{
		tid: m.Tid,
		info: TransferInfo{
			ID:     fmt.Sprintf("i%d-%d", s.seq, m.Tid),
			Dir:    "in",
			Name:   name,
			Rel:    rel,
			Size:   m.Size,
			Status: TransferActive,
			Time:   nowMillis(),
		},
	}
	w, err := s.n.opts.Sink.Create(IncomingFile{Name: name, RelPath: rel, Size: m.Size})
	if err != nil {
		it.info.Status, it.info.Error = TransferFailed, "Dosya oluşturulamadı: "+err.Error()
		s.n.emit(Event{Type: "transfer", Transfer: &it.info})
		s.queue(frFileStop, stopMsg{Tid: m.Tid, Side: "receiver", Reason: "Alıcı dosyayı kaydedemedi"})
		return
	}
	it.w = w
	it.last = time.Now()
	s.mu.Lock()
	s.in[m.Tid] = it
	s.mu.Unlock()
	info := it.info
	s.n.emit(Event{Type: "transfer", Transfer: &info})
}

func (s *session) onData(tid uint32, data []byte) {
	s.mu.Lock()
	it := s.in[tid]
	s.mu.Unlock()
	if it == nil {
		return
	}
	it.mu.Lock()
	if it.aborted {
		it.mu.Unlock()
		return
	}
	if _, err := it.w.Write(data); err != nil {
		it.aborted = true
		it.w.Abort()
		it.info.Status, it.info.Error = TransferFailed, "Yazma hatası: "+err.Error()
		info := it.info
		it.mu.Unlock()
		s.removeIn(tid)
		s.n.emit(Event{Type: "transfer", Transfer: &info})
		s.queue(frFileStop, stopMsg{Tid: tid, Side: "receiver", Reason: "Alıcı dosyayı yazamadı"})
		return
	}
	it.info.Done += int64(len(data))
	if time.Since(it.last) >= progressInterval {
		it.last = time.Now()
		it.info.Speed = it.rate.update(it.info.Done)
		info := it.info
		// Emitted under it.mu: a cancel or disconnect running concurrently
		// marks the transfer aborted under the same lock and emits its final
		// state afterwards, so a stale "active" event can never follow it.
		s.n.emit(Event{Type: "transfer", Transfer: &info})
	}
	it.mu.Unlock()
}

func (s *session) removeIn(tid uint32) {
	s.mu.Lock()
	delete(s.in, tid)
	s.mu.Unlock()
}

func (s *session) onEnd(m endMsg) {
	s.mu.Lock()
	it := s.in[m.Tid]
	delete(s.in, m.Tid)
	s.mu.Unlock()
	if it == nil {
		return
	}
	it.mu.Lock()
	if it.aborted {
		it.mu.Unlock()
		return
	}
	it.aborted = true // no more writes
	var ack ackMsg
	ack.Tid = m.Tid
	if it.info.Done != m.Size || (it.info.Size >= 0 && it.info.Done != it.info.Size) {
		it.w.Abort()
		it.info.Status, it.info.Error = TransferFailed, "Eksik veri alındı"
		ack.Error = "eksik veri"
	} else if path, err := it.w.Commit(); err != nil {
		it.info.Status, it.info.Error = TransferFailed, "Kaydedilemedi: "+err.Error()
		ack.Error = "kaydedilemedi"
	} else {
		it.info.Status, it.info.Path, it.info.Size = TransferDone, path, it.info.Done
		ack.OK = true
	}
	it.info.Speed = 0
	info := it.info
	it.mu.Unlock()
	s.queue(frFileAck, ack)
	s.n.emit(Event{Type: "transfer", Transfer: &info})
}

func (s *session) onStop(m stopMsg) {
	if m.Side == "sender" {
		// The peer cancelled a file it was sending to us.
		s.mu.Lock()
		it := s.in[m.Tid]
		delete(s.in, m.Tid)
		s.mu.Unlock()
		if it == nil {
			return
		}
		it.mu.Lock()
		if !it.aborted {
			it.aborted = true
			it.w.Abort()
			it.info.Status, it.info.Error, it.info.Speed = TransferCanceled, "Gönderen iptal etti", 0
			info := it.info
			it.mu.Unlock()
			s.n.emit(Event{Type: "transfer", Transfer: &info})
			return
		}
		it.mu.Unlock()
		return
	}
	// The peer refused or cancelled a file we are sending.
	s.mu.Lock()
	ot := s.out[m.Tid]
	s.mu.Unlock()
	if ot != nil {
		reason := m.Reason
		if reason == "" {
			reason = "Alıcı iptal etti"
		}
		select {
		case ot.remoteStop <- reason:
		default:
		}
	}
}

// ---- sending ---------------------------------------------------------------

func (s *session) sendText(text string) error {
	if strings.TrimSpace(text) == "" {
		return errors.New("metin boş")
	}
	if len(text) > maxTextLen {
		return errTextTooLong
	}
	id := fmt.Sprintf("t%d", s.n.textCounter.Add(1))
	// JSON escaping can make a text several times longer (by default "<",
	// ">" and "&" become 6 bytes each, control characters too). A frame
	// above maxControlFrame makes the receiver drop the whole connection,
	// so check the encoded size, not just the text length.
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(textMsg{ID: id, Text: text}); err != nil {
		return err
	}
	payload := strings.TrimSuffix(b.String(), "\n")
	if len(payload) > maxControlFrame {
		return errTextTooLong
	}
	if err := s.write(frText, []byte(payload)); err != nil {
		return err
	}
	s.n.emit(Event{Type: "text", Text: &TextInfo{ID: id, Dir: "out", Text: text, Time: nowMillis()}})
	return nil
}

func (s *session) cancelTransfer(id string) {
	s.mu.Lock()
	var ot *outTransfer
	for _, o := range s.out {
		if o.info.ID == id {
			ot = o
		}
	}
	var it *inTransfer
	for tid, i := range s.in {
		if i.info.ID == id {
			it = i
			delete(s.in, tid)
		}
	}
	s.mu.Unlock()
	if ot != nil {
		ot.stopOnce.Do(func() { close(ot.stop) })
	}
	if it != nil {
		it.mu.Lock()
		if !it.aborted {
			it.aborted = true
			it.w.Abort()
			it.info.Status, it.info.Error, it.info.Speed = TransferCanceled, "İptal edildi", 0
			info := it.info
			it.mu.Unlock()
			s.queue(frFileStop, stopMsg{Tid: it.tid, Side: "receiver", Reason: "Alıcı iptal etti"})
			s.n.emit(Event{Type: "transfer", Transfer: &info})
			return
		}
		it.mu.Unlock()
	}
}

func (s *session) sendFile(ctx context.Context, name, rel string, size int64, r io.Reader) error {
	tid := s.n.tidCounter.Add(1)
	ot := &outTransfer{
		tid: tid,
		info: TransferInfo{
			ID:     fmt.Sprintf("o%d", tid),
			Dir:    "out",
			Name:   SanitizeName(name),
			Rel:    SanitizeRelPath(rel),
			Size:   size,
			Status: TransferActive,
			Time:   nowMillis(),
		},
		ack:        make(chan ackMsg, 1),
		stop:       make(chan struct{}),
		remoteStop: make(chan string, 1),
	}
	s.mu.Lock()
	s.out[tid] = ot
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.out, tid)
		s.mu.Unlock()
	}()
	emit := func() {
		info := ot.info
		s.n.emit(Event{Type: "transfer", Transfer: &info})
	}
	finish := func(status, msg string) error {
		ot.info.Status, ot.info.Error, ot.info.Speed = status, msg, 0
		emit()
		if status == TransferDone {
			return nil
		}
		return errors.New(msg)
	}
	emit()

	if err := s.writeJSON(frFileBegin, beginMsg{Tid: tid, Name: name, Rel: rel, Size: size}); err != nil {
		return finish(TransferFailed, "Bağlantı koptu")
	}
	sendStop := func() {
		_ = s.writeJSON(frFileStop, stopMsg{Tid: tid, Side: "sender"})
	}

	chunk := chunkSize
	if s.raw.via() == "bluetooth" {
		chunk = btChunkSize
	}
	buf := make([]byte, frameHeader+4+chunk)
	buf[0] = frFileData
	binary.BigEndian.PutUint32(buf[frameHeader:], tid)
	var rt rate
	last := time.Now()
	for {
		select {
		case <-ctx.Done():
			sendStop()
			return finish(TransferCanceled, "İptal edildi")
		case <-ot.stop:
			sendStop()
			return finish(TransferCanceled, "İptal edildi")
		case reason := <-ot.remoteStop:
			return finish(TransferCanceled, reason)
		case <-s.done:
			return finish(TransferFailed, "Bağlantı koptu")
		default:
		}
		n, rerr := io.ReadFull(r, buf[frameHeader+4:])
		if n > 0 {
			binary.BigEndian.PutUint32(buf[1:], uint32(4+n))
			if err := s.writeRaw(buf[:frameHeader+4+n]); err != nil {
				return finish(TransferFailed, "Bağlantı koptu")
			}
			ot.info.Done += int64(n)
			if time.Since(last) >= progressInterval {
				last = time.Now()
				ot.info.Speed = rt.update(ot.info.Done)
				emit()
			}
		}
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
		if rerr != nil {
			sendStop()
			if ctx.Err() != nil {
				return finish(TransferCanceled, "İptal edildi")
			}
			return finish(TransferFailed, "Dosya okunamadı: "+rerr.Error())
		}
	}
	if size >= 0 && ot.info.Done != size {
		sendStop()
		return finish(TransferFailed, "Dosya boyutu değişti")
	}
	if err := s.writeJSON(frFileEnd, endMsg{Tid: tid, Size: ot.info.Done}); err != nil {
		return finish(TransferFailed, "Bağlantı koptu")
	}
	ot.info.Speed = 0
	emit()
	select {
	case a := <-ot.ack:
		if a.OK {
			return finish(TransferDone, "")
		}
		return finish(TransferFailed, "Alıcı kaydedemedi: "+a.Error)
	case reason := <-ot.remoteStop:
		return finish(TransferCanceled, reason)
	case <-s.done:
		return finish(TransferFailed, "Bağlantı koptu")
	case <-ot.stop:
		return finish(TransferCanceled, "İptal edildi")
	}
}
