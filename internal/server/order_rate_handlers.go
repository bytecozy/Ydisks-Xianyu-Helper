package server

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	orderapp "xianyu-go/internal/application/orders"
	"xianyu-go/internal/auth"
)

type rateBuyerRequest struct {
	Feedback string `json:"feedback"`
}

type rateBuyerResponse struct {
	OrderID string `json:"order_id"`
	Status  string `json:"status"`
	Message string `json:"message"`
}

// rateBuyer 由卖家给一笔已完成（completed）订单的买家发送好评（货源台 goofish 专用，逐单，只请求平台一次）。
func (s *Server) rateBuyer(w http.ResponseWriter, r *http.Request) {
	orderID := strings.TrimSpace(chi.URLParam(r, "order_id"))
	if orderID == "" {
		writeErr(w, http.StatusBadRequest, "缺少订单ID")
		return
	}
	var payload rateBuyerRequest
	if r.Body != nil {
		if err := json.NewDecoder(io.LimitReader(r.Body, 16*1024)).Decode(&payload); err != nil && !errors.Is(err, io.EOF) {
			writeErr(w, http.StatusBadRequest, "请求体 JSON 格式无效")
			return
		}
	}
	sess := auth.SessionFromContext(r.Context())
	result, err := s.orders().RateBuyer(r.Context(), orderapp.RateBuyerRequest{
		UserID:   sess.UserID,
		OrderID:  orderID,
		Feedback: payload.Feedback,
	})
	if errors.Is(err, orderapp.ErrOrderRateUnavailable) {
		writeInternalErr(w, r, http.StatusServiceUnavailable, err.Error(), err)
		return
	}
	if err != nil {
		writeInternalErr(w, r, http.StatusInternalServerError, "评价买家失败", err)
		return
	}
	switch result.Status {
	case "succeeded", "already_rated":
		writeJSON(w, http.StatusOK, rateBuyerResponse{OrderID: orderID, Status: result.Status, Message: result.Message})
	case "invalid":
		writeErr(w, http.StatusBadRequest, result.Message)
	case "not_found":
		writeErr(w, http.StatusNotFound, result.Message)
	case "forbidden":
		writeErr(w, http.StatusForbidden, result.Message)
	case "not_rateable":
		writeErrDetails(w, http.StatusConflict, "order_not_rateable", result.Message, "", nil)
	case "uncertain":
		logInternalFailure(r.Context(), http.StatusBadGateway, errors.New(result.Message))
		writeErrDetails(w, http.StatusBadGateway, "order_rate_uncertain", result.Message, "", nil)
	default:
		logInternalFailure(r.Context(), http.StatusBadGateway, errors.New(result.Message))
		writeErrDetails(w, http.StatusBadGateway, "order_rate_failed", result.Message, "", nil)
	}
}
