package plugin

import (
	"errors"
	"strings"

	uerr "github.com/ucloud/ucloud-sdk-go/ucloud/error"
)

// QueryMetricDataSet 单次最多接受 10 条 MetricInfos。
// 原版最多选择 20 个资源，超过 10 个时顺序拆批；较小的查询沿用原始调用。
func (d *Datasource) queryMetricDataBatches(payload map[string]interface{}, metricInfos []map[string]interface{}) (map[string]interface{}, string, error) {
	const batchSize = 10
	if len(metricInfos) <= batchSize {
		return d.uclient.Invoke(payload)
	}

	var list, invalidIDs []interface{}
	var traceIDs []string
	invalid := make(map[string]bool)
	returned := make(map[string]bool)
	succeeded := false
	var firstBatchError error
	for start := 0; start < len(metricInfos); start += batchSize {
		batchPayload := make(map[string]interface{}, len(payload))
		for key, value := range payload {
			batchPayload[key] = value
		}
		batchPayload["MetricInfos"] = metricInfos[start:min(start+batchSize, len(metricInfos))]
		raw, traceID, err := d.uclient.Invoke(batchPayload)
		if err != nil {
			// 整批资源均失效时仍需完成另一批，保留原有部分成功出图行为。
			var apiError uerr.Error
			if errors.As(err, &apiError) && apiError.Name() == uerr.ErrRetCode && apiError.Code() == 219227 && strings.TrimSpace(apiError.Message()) == "查询数据全部失败" {
				if firstBatchError == nil {
					firstBatchError = err
				}
				continue
			}
			return nil, "", err
		}
		if err := checkRetCode(raw, "QueryMetricDataSet"); err != nil {
			return nil, "", err
		}
		succeeded = true
		dataMap, _ := raw["Data"].(map[string]interface{})
		items, _ := dataMap["List"].([]interface{})
		list = append(list, items...)
		for _, metric := range toMapSlice(dataMap["List"]) {
			for _, result := range toMapSlice(metric["Results"]) {
				returned[asString(result["ResourceId"])] = true
			}
		}
		for _, id := range toStringSlice(dataMap["InvalidResourceIds"]) {
			if !invalid[id] {
				invalid[id] = true
				invalidIDs = append(invalidIDs, id)
			}
		}
		if traceID != "" {
			traceIDs = append(traceIDs, traceID)
		}
	}
	if !succeeded {
		return nil, "", firstBatchError
	}

	// 汇总全部未返回的资源，交给原版 buildDataResponse 生成失败提示。
	for _, info := range metricInfos {
		id := asString(info["ResourceId"])
		if id != "" && !returned[id] && !invalid[id] {
			invalid[id] = true
			invalidIDs = append(invalidIDs, id)
		}
	}
	return map[string]interface{}{
		"RetCode": float64(0),
		"Data": map[string]interface{}{
			"List":               list,
			"InvalidResourceIds": invalidIDs,
		},
	}, strings.Join(traceIDs, ","), nil
}
