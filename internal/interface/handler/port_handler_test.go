package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/kazumadev619-dev/fishing-api/internal/domain"
	"github.com/kazumadev619-dev/fishing-api/internal/domain/entity"
	"github.com/stretchr/testify/assert"
)

type stubPortLister struct {
	ports []*entity.Port
	err   error
	got   []string
}

func (s *stubPortLister) List(_ context.Context, prefectureCode string) ([]*entity.Port, error) {
	s.got = append(s.got, prefectureCode)
	return s.ports, s.err
}

// 期待する本文は Next の src/app/api/ports/route.ts の応答の形。
func TestPortHandler_GetPorts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	id := uuid.MustParse("11111111-2222-3333-4444-555555555555")
	name, lat, lon := "東京都", 35.65, 139.75

	tests := []struct {
		name       string
		url        string
		stub       stubPortLister
		wantPref   string
		wantStatus int
		wantBody   string
	}{
		{
			name: "絞り込み",
			url:  "/api/ports?prefecture_code=13",
			stub: stubPortLister{ports: []*entity.Port{
				{ID: id, Name: "芝浦", PrefectureCode: "13", PrefectureName: &name, PortCode: "2", Latitude: &lat, Longitude: &lon},
				{ID: id, Name: "無名", PrefectureCode: "13", PortCode: "3"},
			}},
			wantPref:   "13",
			wantStatus: http.StatusOK,
			wantBody: `{"total":2,"ports":[
				{"id":"11111111-2222-3333-4444-555555555555","name":"芝浦","prefecture_code":"13","prefecture_name":"東京都","port_code":"2","latitude":35.65,"longitude":139.75},
				{"id":"11111111-2222-3333-4444-555555555555","name":"無名","prefecture_code":"13","prefecture_name":null,"port_code":"3","latitude":null,"longitude":null}]}`,
		},
		{name: "指定なし・0件", url: "/api/ports", wantStatus: http.StatusOK, wantBody: `{"ports":[],"total":0}`},
		{name: "重複キーは先頭", url: "/api/ports?prefecture_code=13&prefecture_code=14", wantPref: "13", wantStatus: http.StatusOK, wantBody: `{"ports":[],"total":0}`},
		{name: "UTF-8 でない値は置き換える", url: "/api/ports?prefecture_code=%FF", wantPref: "�", wantStatus: http.StatusOK, wantBody: `{"ports":[],"total":0}`},
		{
			name: "想定外の失敗", url: "/api/ports", stub: stubPortLister{err: errors.New("secret detail")},
			wantStatus: http.StatusInternalServerError, wantBody: `{"error":"港情報の取得に失敗しました"}`,
		},
		{
			name: "DB に繋がらない", url: "/api/ports", stub: stubPortLister{err: domain.ErrDBUnavailable},
			wantStatus: http.StatusServiceUnavailable,
			wantBody:   `{"error":"一時的に利用できません。時間をおいて再度お試しください。","code":"DB_UNAVAILABLE"}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := gin.New()
			RegisterOpenAPI(r, nil, nil, nil, NewPortHandler(&tt.stub), nil)
			w := httptest.NewRecorder()
			r.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, tt.url, nil))

			assert.Equal(t, tt.wantStatus, w.Code)
			assert.JSONEq(t, tt.wantBody, w.Body.String())
			assert.Empty(t, w.Header().Get("Cache-Control"), "Next はキャッシュのヘッダーを付けない")
			assert.Equal(t, []string{tt.wantPref}, tt.stub.got)
		})
	}
}
