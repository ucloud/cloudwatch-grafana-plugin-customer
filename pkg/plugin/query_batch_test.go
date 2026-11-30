package plugin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/grafana/grafana-plugin-sdk-go/backend"
)

func TestQueryMetricResourceBatches(t *testing.T) {
	for _, count := range []int{1, 10, 11, 20} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]interface{}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
					return
				}
				number := requests.Add(1)
				infos := payload["MetricInfos"].([]interface{})
				if len(infos) > 10 {
					writeBatchResponse(w, number, map[string]interface{}{"RetCode": 219999, "Message": "MetricInfos maximum is 10"})
					return
				}
				for key, want := range map[string]interface{}{
					"Action": "QueryMetricDataSet", "ProjectId": "project-test", "Region": "test03",
					"ProductKey": "uhost", "CalcMethod": "avg", "Period": float64(60),
					"StartTime": float64(1700000000), "EndTime": float64(1700003600),
				} {
					if payload[key] != want {
						t.Errorf("%s = %v, want %v", key, payload[key], want)
					}
				}
				var results []interface{}
				for _, raw := range infos {
					info := raw.(map[string]interface{})
					wantTags := []interface{}{map[string]interface{}{"TagKey": "disk", "TagValues": []interface{}{"vda", "vdb"}}}
					if info["Metric"] != "cpu" || !reflect.DeepEqual(info["TagList"], wantTags) {
						t.Errorf("metric or tags changed: %v", info)
					}
					results = append(results, batchTestResult(info["ResourceId"]))
				}
				writeBatchResponse(w, number, map[string]interface{}{"RetCode": 0, "Data": map[string]interface{}{
					"List": []interface{}{map[string]interface{}{"Metric": "cpu", "Results": results}},
				}})
			}))
			defer server.Close()
			ds := &Datasource{uclient: NewUCloudClient("test-public", "test-private", server.URL, "")}
			response, err := ds.QueryData(context.Background(), batchTestQuery(count))
			if err != nil {
				t.Fatal(err)
			}
			got := response.Responses["A"]
			if got.Error != nil || len(got.Frames) != count {
				t.Fatalf("error %v, got %d frames, want %d", got.Error, len(got.Frames), count)
			}
			for i, frame := range got.Frames {
				if frame.Name != fmt.Sprintf("cpu-r-%02d", i) {
					t.Errorf("resource order or contents changed: %s", frame.Name)
				}
				if frame.Meta != nil && len(frame.Meta.Notices) != 0 {
					t.Errorf("incorrect missing-resource notice: %v", frame.Meta.Notices)
				}
			}
			if requests.Load() != int32((count+9)/10) {
				t.Errorf("request count = %d", requests.Load())
			}
		})
	}
}

func TestQueryMetricBatchPartialFailure(t *testing.T) {
	for _, survivor := range []int{0, 19, -1} {
		t.Run(fmt.Sprint(survivor), func(t *testing.T) {
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload map[string]interface{}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
					return
				}
				var results []interface{}
				for _, raw := range payload["MetricInfos"].([]interface{}) {
					id := raw.(map[string]interface{})["ResourceId"]
					if survivor >= 0 && id == fmt.Sprintf("r-%02d", survivor) {
						results = append(results, batchTestResult(id))
					}
				}
				body := map[string]interface{}{"RetCode": 219227, "Message": "查询数据全部失败"}
				if len(results) != 0 {
					// Omit InvalidResourceIds to verify the aggregate still counts every missing ID.
					body = map[string]interface{}{"RetCode": 0, "Data": map[string]interface{}{
						"List": []interface{}{map[string]interface{}{"Metric": "cpu", "Results": results}},
					}}
				}
				writeBatchResponse(w, requests.Add(1), body)
			}))
			defer server.Close()
			ds := &Datasource{uclient: NewUCloudClient("test-public", "test-private", server.URL, "")}
			response, err := ds.QueryData(context.Background(), batchTestQuery(20))
			if err != nil {
				t.Fatal(err)
			}
			got := response.Responses["A"]
			if survivor < 0 {
				if got.Error == nil || len(got.Frames) != 0 {
					t.Fatalf("expected all-failed error, got %+v", got)
				}
				return
			}
			if got.Error != nil || len(got.Frames) != 1 {
				t.Fatalf("surviving resource lost: %+v", got)
			}
			notices := got.Frames[0].Meta.Notices
			if len(notices) != 1 || !strings.Contains(notices[0].Text, "1/20") || !strings.Contains(notices[0].Text, "19 个资源") {
				t.Fatalf("incorrect missing-resource total: %v", notices)
			}
			if requests.Load() != 2 {
				t.Fatalf("remaining batch not queried: %d", requests.Load())
			}
		})
	}
}

func TestQueryMetricBatchOtherErrorsRemainFatal(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeBatchResponse(w, requests.Add(1), map[string]interface{}{"RetCode": 170, "Message": "invalid credentials"})
	}))
	defer server.Close()
	ds := &Datasource{uclient: NewUCloudClient("test-public", "test-private", server.URL, "")}
	response, err := ds.QueryData(context.Background(), batchTestQuery(20))
	if err != nil {
		t.Fatal(err)
	}
	if response.Responses["A"].Error == nil || len(response.Responses["A"].Frames) != 0 || requests.Load() != 1 {
		t.Fatalf("credential error must stay fatal: %+v", response.Responses["A"])
	}
}

func TestQueryMetricBatchFieldErrorsRemainFatal(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		number := requests.Add(1)
		if number == 2 {
			writeBatchResponse(w, number, map[string]interface{}{"RetCode": 219227, "Message": "字段不合法"})
			return
		}
		var results []interface{}
		for i := 0; i < 10; i++ {
			results = append(results, batchTestResult(fmt.Sprintf("r-%02d", i)))
		}
		writeBatchResponse(w, number, map[string]interface{}{"RetCode": 0, "Data": map[string]interface{}{
			"List": []interface{}{map[string]interface{}{"Metric": "cpu", "Results": results}},
		}})
	}))
	defer server.Close()
	ds := &Datasource{uclient: NewUCloudClient("test-public", "test-private", server.URL, "")}
	response, err := ds.QueryData(context.Background(), batchTestQuery(20))
	if err != nil {
		t.Fatal(err)
	}
	got := response.Responses["A"]
	if got.Error == nil || !strings.Contains(got.Error.Error(), "字段不合法") || len(got.Frames) != 0 || requests.Load() != 2 {
		t.Fatalf("field error must stay fatal after a successful batch: %+v", got)
	}
}

func batchTestQuery(count int) *backend.QueryDataRequest {
	ids := make([]string, count)
	for i := range ids {
		ids[i] = fmt.Sprintf("r-%02d", i)
	}
	body, _ := json.Marshal(QueryModel{ProjectID: "project-test", Region: "test03", ProductKey: "uhost", Metric: "cpu", CalcMethod: "avg",
		ResourceIDs: ids, Tags: []TagPair{{Key: "disk", Values: []string{"vda", "vdb"}}}})
	return &backend.QueryDataRequest{Queries: []backend.DataQuery{{RefID: "A", JSON: body,
		TimeRange: backend.TimeRange{From: time.Unix(1700000000, 0), To: time.Unix(1700003600, 0)}}}}
}

func batchTestResult(id interface{}) map[string]interface{} {
	return map[string]interface{}{"ResourceId": id, "Values": []interface{}{map[string]interface{}{"Timestamp": 1700000000, "Value": 42}}}
}

func writeBatchResponse(w http.ResponseWriter, number int32, body map[string]interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-UCLOUD-REQUEST-UUID", fmt.Sprintf("batch-%d", number))
	_ = json.NewEncoder(w).Encode(body)
}
