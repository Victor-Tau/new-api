package sharedrelay

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/internal/domain"
	"github.com/QuantumNous/new-api/internal/mesh"
)

// Execute carries [BE32 size | execution JSON] [BE32 size | route JSON]
// followed by the exact request bytes. The plan covers the second header
// and body, and the operation grant covers the entire sequence.
func encodeHeader(v any) ([]byte, error) {
	raw, err := common.Marshal(v)
	if err != nil || len(raw) > mesh.RelayHeaderLimit-4 {
		return nil, errInvalid
	}
	p := make([]byte, 4, len(raw)+4)
	binary.BigEndian.PutUint32(p, uint32(len(raw)))
	return append(p, raw...), nil
}

func decodeHeader(raw []byte, v any) ([]byte, error) {
	if len(raw) < 4 {
		return nil, errInvalid
	}
	n := int64(binary.BigEndian.Uint32(raw)) + 4
	if n <= 4 || n > mesh.RelayHeaderLimit || n >= int64(len(raw)) ||
		common.DecodeStrictJSON(bytes.NewReader(raw[4:n]), v) != nil {
		return nil, errInvalid
	}
	return raw[n:], nil
}

func (s *server) serveExecution(w http.ResponseWriter, r *http.Request) {
	peer := mesh.Peer(r.Context())
	if peer != domain.Retail && peer != domain.Enterprise {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	var e Execution
	body, err := decodeHeader(mesh.RelayBytes(r.Context()), &e)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	e.Body = body
	s.execute(w, r, peer, e)
}

// Only the initial status, plug-in audit and terminal receipt are JSON.
// A data frame is [BE32 size | bytes]. Bit 31 identifies a control frame.
const controlBit uint32 = 1 << 31

type frameWriter struct {
	dst     io.Writer
	started bool
}

func (w *frameWriter) write(f frame) error {
	var control []byte
	if len(f.Data) == 0 || !w.started {
		var err error
		control, err = common.Marshal(f)
		if err != nil {
			return err
		}
	}
	prefix, err := framePrefix(control, len(f.Data))
	if err != nil {
		return err
	}
	if _, err = w.dst.Write(prefix); err != nil {
		return err
	}
	if len(f.Data) == 0 {
		return nil
	}
	w.started = true
	_, err = w.dst.Write(f.Data)
	return err
}

func readFrames(src io.Reader, ref Reference, send func(int, string, []byte), audit func(*PluginAudit)) (*Receipt, error) {
	r := bufio.NewReader(src)
	var meta frame
	var data []byte
	var audited, started bool
	for {
		var header [4]byte
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return nil, io.ErrUnexpectedEOF
		}
		word := binary.BigEndian.Uint32(header[:])
		size := word &^ controlBit
		if size == 0 || size > maxResponse {
			return nil, errInvalid
		}
		if word&controlBit == 0 {
			if !started {
				return nil, errInvalid
			}
			if cap(data) < int(size) {
				data = make([]byte, size)
			}
			data = data[:size]
			if _, err := io.ReadFull(r, data); err != nil {
				return nil, err
			}
			send(meta.Status, meta.ContentType, data)
			continue
		}
		if size > mesh.RelayHeaderLimit {
			return nil, errInvalid
		}
		var control frame
		lr := io.LimitedReader{R: r, N: int64(size)}
		if common.DecodeStrictJSON(&lr, &control) != nil || lr.N != 0 {
			return nil, errInvalid
		}
		switch {
		case control.Receipt != nil:
			if control.Audit != nil || !control.Receipt.Valid(ref) || control.Status != 0 || control.ContentType != "" {
				return nil, errInvalid
			}
			return control.Receipt, nil
		case control.Audit != nil:
			if started || audited || !control.Audit.Valid() || control.Status != 0 || control.ContentType != "" {
				return nil, errInvalid
			}
			if audit != nil {
				audit(control.Audit)
			}
			audited = true
		default:
			if started || (control.Status != 0 && control.Status/100 != 2) {
				return nil, errInvalid
			}
			started = true
			meta = control
		}
	}
}
