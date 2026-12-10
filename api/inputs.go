package api

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/engine"
)

const (
	// maxMultipartBytes bounds a whole intake request: the spec part, 25 MiB of files and the parts' own headers.
	maxMultipartBytes = decode.DefaultMaxMessageBytes + 25<<20 + 1<<20
	specPart          = "spec"
	inputPart         = "input"
)

func isMultipart(r *http.Request) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && media == "multipart/form-data"
}

// createTaskWithInputs takes POST /v1/tasks as multipart/form-data: the spec part, then one input part per
// manifest entry in its order. Each file streams to a staging directory beside the task input dirs while it is
// hashed, so no file is held in memory; the engine renames the directory into place in the transaction that
// records the task. A repeat or a refusal leaves nothing behind.
func createTaskWithInputs(e *engine.Engine, runRoot contract.AbsPath) func(http.ResponseWriter, *http.Request, contract.Actor) (int, any, error) {
	return func(w http.ResponseWriter, r *http.Request, actor contract.Actor) (int, any, error) {
		reader, err := multipartOf(r, http.MaxBytesReader(w, r.Body, maxMultipartBytes))
		if err != nil {
			return 0, nil, invalid(err)
		}
		spec, submit, err := specFromPart(reader)
		if err != nil {
			return 0, nil, err
		}
		if refusal := engine.InputsRefusal(spec); refusal != nil {
			return 0, nil, refusal
		}
		root := engine.InputsRoot(string(runRoot))
		if err := os.MkdirAll(root, 0o700); err != nil {
			return 0, nil, err
		}
		staged, err := os.MkdirTemp(root, ".staging-")
		if err != nil {
			return 0, nil, err
		}
		// A placed directory is gone from here, so this removes only what intake did not use.
		defer func() { _ = os.RemoveAll(staged) }()
		if err := stageInputs(reader, spec.Inputs, staged); err != nil {
			return 0, nil, err
		}
		reply, err := e.CreateTaskWithInputs(r.Context(), actor, spec, submit, staged)
		return intakeStatus(reply), reply, err
	}
}

func multipartOf(r *http.Request, body io.Reader) (*multipart.Reader, error) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || params["boundary"] == "" {
		return nil, errors.New("a multipart request names its boundary")
	}
	return multipart.NewReader(body, params["boundary"]), nil
}

// specFromPart reads the first part, which must be the spec, as a JSON document of at most one message.
func specFromPart(mr *multipart.Reader) (contract.TaskSpec, contract.SHA256, error) {
	part, err := mr.NextPart()
	if err != nil || part.FormName() != specPart {
		return contract.TaskSpec{}, "", invalidAt("", "the first part is named spec")
	}
	body, err := io.ReadAll(io.LimitReader(part, decode.DefaultMaxMessageBytes+1))
	if err != nil || len(body) > decode.DefaultMaxMessageBytes {
		return contract.TaskSpec{}, "", invalidAt("", "the spec part is unreadable or too large")
	}
	return specOf(body)
}

// stageInputs writes each manifest entry's part into dir, read-only, refusing a part that is not the entry at its
// place by name, length or digest, and a part left over after the last entry.
func stageInputs(mr *multipart.Reader, inputs []contract.TaskInput, dir string) error {
	for i, in := range inputs {
		at := "/inputs/" + strconv.Itoa(i)
		part, err := mr.NextPart()
		switch {
		case errors.Is(err, io.EOF):
			return invalidAt(at, "the part of "+string(in.Name)+" is missing")
		case err != nil:
			return invalidAt(at, "the request body is unreadable")
		case part.FormName() != inputPart || part.FileName() != string(in.Name):
			return invalidAt(at, "this part is not an input named "+string(in.Name))
		}
		if err := stageFile(part, in, filepath.Join(dir, string(in.Name))); err != nil {
			var mismatch partMismatch
			if errors.As(err, &mismatch) {
				return invalidAt(at, string(mismatch))
			}
			return err
		}
	}
	if _, err := mr.NextPart(); !errors.Is(err, io.EOF) {
		return invalidAt("/inputs", "the request holds a part beyond the manifest")
	}
	return nil
}

// partMismatch is a part that is not the manifest entry it stands at.
type partMismatch string

func (m partMismatch) Error() string { return string(m) }

// stageFile copies one part to path (created read-only, never over another file) while hashing it, and refuses
// bytes that are not the entry's.
func stageFile(part io.Reader, in contract.TaskInput, path string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	if err != nil {
		return err
	}
	sum := sha256.New()
	// One byte past the entry's size tells a longer part from an exact one without reading it all.
	n, err := io.Copy(io.MultiWriter(file, sum), io.LimitReader(part, int64(in.SizeBytes)+1))
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return partMismatch("the part is unreadable")
	case n != int64(in.SizeBytes):
		return partMismatch("the part's length is not the entry's size_bytes")
	case hex.EncodeToString(sum.Sum(nil)) != string(in.SHA256):
		return partMismatch("the part's bytes are not the entry's sha256")
	}
	return nil
}
