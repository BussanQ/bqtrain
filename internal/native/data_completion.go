package native

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// Pin the selected resident for the request. Dataset helpers never implicitly
// load a model, call a desktop tool or change the active chat.
func (s *Service) localDataCompletion(ctx context.Context, model, quant string, request M) (M, error) {
	return s.dataModelRequest(ctx, model, quant, "/v1/chat/completions", request)
}

func (s *Service) dataModelRequest(ctx context.Context, model, quant, path string, request M) (M, error) {
	return s.requestResident(ctx, nil, model, quant, path, request)
}

// Pin the actual process as well as the model ID for multi-request jobs.
func (s *Service) requestResident(ctx context.Context, expected *server, model, quant, path string, request M) (M, error) {
	if !s.owner() {
		return nil, noAccess
	}
	if model == "local" {
		model = ""
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	key := "data-" + randomID()
	s.mu.Lock()
	srv := s.resident(model)
	if srv == nil || expected != nil && srv != expected || quant != "" && srv.q != quant || s.closing {
		s.mu.Unlock()
		return nil, errors.New("请先在模型库加载所选本机模型和量化版本")
	}
	s.active[key] = &generation{srv: srv, cancel: cancel}
	s.mu.Unlock()
	defer s.releaseGeneration(key)
	request["model"] = srv.alias
	var res *http.Response
	var err error
	if path == "/v1/chat/completions" {
		request["stream"] = false
		delete(request, "enable_tools")
		delete(request, "native_tools")
		res, err = s.complete(ctx, srv, request)
	} else {
		res, err = srv.do(ctx, path, request)
	}
	if err != nil {
		return nil, err
	}
	return readDataModelResponse(res)
}

func readDataModelResponse(res *http.Response) (M, error) {
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("模型请求失败，HTTP %d", res.StatusCode)
	}
	var body M
	if err := json.NewDecoder(io.LimitReader(res.Body, 32<<20)).Decode(&body); err != nil || body == nil {
		return nil, badReply
	}
	return body, nil
}
