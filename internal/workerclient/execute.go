package workerclient

import (
	"Flowcron/internal/executor"
	"Flowcron/internal/model"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync/atomic"
	"time"
)

// 把执行器的执行结果汇报给server
func buildReport(workerID string,
	item AcquireItem,
	result *executor.Result,
	executeErr error) ReportRequest {

	if executeErr == nil && result == nil {
		executeErr = fmt.Errorf("执行器未返回执行结果")
	}
	report := ReportRequest{
		WorkerID:   workerID,
		InstanceID: item.InstanceID,
		LeaseToken: item.LeaseToken,
	}
	switch {
	case executeErr == nil:
		report.Status = model.TaskAttemptStatusSuccess
		report.Summary = result.Summary
		report.Result = result.Output
	case errors.Is(executeErr, context.DeadlineExceeded):
		report.Status = model.TaskAttemptStatusTimeout
		report.ErrorCode = "TASK_TIMEOUT"
		report.ErrorMessage = executeErr.Error()
	case errors.Is(executeErr, ErrCanceledByServer):
		report.Status = model.TaskAttemptStatusCanceled
		report.ErrorCode = "SERVER_CANCELED"
		report.ErrorMessage = executeErr.Error()

	default:
		report.Status = model.TaskAttemptStatusFailed
		report.ErrorCode = "EXECUTION_FAILED"
		report.ErrorMessage = executeErr.Error()

	}
	return report

}

func runOne(processCtx context.Context,
	client *Client,
	registry *executor.Registry,
	workerID string,
	item AcquireItem) error {
	selected, ok := registry.Get(item.TaskType)
	if !ok {
		report := buildReport(workerID, item, nil,
			fmt.Errorf("不支持的任务类型: %s", item.TaskType))
		report.ErrorCode = "UNSUPPORTED_TASK_TYPE"

		reportCtx, cancel := context.WithTimeout(processCtx, 5*time.Second)
		defer cancel()
		return reportWithRetry(reportCtx, client, report, item.AttemptID)

	}
	//创建ticker用来周期续租
	renewAttemptTicker := time.NewTicker(5 * time.Second)
	defer renewAttemptTicker.Stop()
	//组装请求
	req := &RenewAttemptRequest{
		WorkerID:   workerID,
		InstanceID: item.InstanceID,
		LeaseToken: item.LeaseToken,
	}

	//得到了执行类型 下面开始执行
	taskCtx, cancelTask := context.WithTimeout(processCtx, time.Duration(item.TimeoutSeconds)*time.Second)
	defer cancelTask()
	leaseDone := make(chan struct{})
	var cancelRequested atomic.Bool

	go func() {
		defer close(leaseDone)
		for {
			select {
			//续租
			case <-renewAttemptTicker.C:
				renewAttempcCtx, cancel := context.WithTimeout(taskCtx, 2*time.Second)
				resp, err := client.RenewAttempt(renewAttempcCtx, item.AttemptID, req)
				cancel()
				if err != nil {
					//租约失败 可重试或报错
					fmt.Printf("租约失败")

				}
				if resp != nil && resp.CancelRequested {
					cancelRequested.Store(resp.CancelRequested)
					cancelTask()
				}
			case <-taskCtx.Done():
				return

			}
		}

	}()

	result, executeErr := selected.Execute(taskCtx, executor.Input{Payload: item.Payload})

	cancelTask()
	<-leaseDone
	var report ReportRequest

	report = buildReport(workerID, item, result, executeErr)
	//任务被取消 汇报取消
	if cancelRequested.Load() &&
		errors.Is(executeErr, context.Canceled) {
		report = buildReport(
			workerID,
			item,
			nil,
			ErrCanceledByServer,
		)
	}

	reportCtx, cancelReport := context.WithTimeout(processCtx, 30*time.Second)
	defer cancelReport()

	return reportWithRetry(reportCtx, client, report, item.AttemptID)

}

func reportWithRetry(ctx context.Context, client *Client, report ReportRequest, attempID uint64) error {
	for attempt := 1; attempt < 6; attempt++ {

		err := client.Report(ctx, report, attempID)
		lastError := err
		if err == nil {
			return nil
		}
		//不可重试的错误
		if err != nil && !shouldRetryReport(err) {
			return fmt.Errorf("Report 上报失败: %w", err)
		}
		//可重试的错误
		if attempt == 5 {
			return lastError
		}
		waitSecond := 1 << (attempt - 1)
		waitDuration := time.Second * time.Duration(waitSecond)
		ticker := time.NewTicker(waitDuration)

		select {
		case <-ctx.Done():
			return lastError
		case <-ticker.C:
			ticker.Stop()

		}

	}
	return nil
}

func shouldRetryReport(err error) bool {
	if errors.Is(err, context.Canceled) {
		return false
	}

	var apiErr *APIError
	if errors.As(err, &apiErr) {
		switch apiErr.HTTPStatus {
		case http.StatusInternalServerError, // 500
			http.StatusBadGateway,         // 502
			http.StatusServiceUnavailable, // 503
			http.StatusGatewayTimeout:     // 504
			return true
		default:
			return false
		}
	}

	// Client 的网络请求错误通常包装在 url.Error 中。
	var urlErr *url.Error
	if errors.As(err, &urlErr) {
		return true
	}

	// 响应读取过程中也可能遇到网络层错误。
	var netErr net.Error
	return errors.As(err, &netErr)

}
