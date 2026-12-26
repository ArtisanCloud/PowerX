package logger

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/ArtisanCloud/PowerX/pkg/utils/logger/config"
	lumberjack "github.com/ArtisanCloud/PowerX/pkg/utils/logger/lib"
	"github.com/ArtisanCloud/PowerX/pkg/utils/logger/runtimebuffer"
	"github.com/ArtisanCloud/PowerX/pkg/utils/logger/utils"
	"github.com/ArtisanCloud/PowerX/pkg/utils/logger/writer"
	"os"
	"reflect"
	"sort"
	"strings"
	"sync"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

type Logger struct {
	driver *zap.Logger
	config config.LogConfig
	loki   *writer.HTTPWriter
	otlp   *writer.HTTPWriter
}

// 全局变量用来存储 Logger 实例
var (
	once           sync.Once
	instance       *Logger
	globalInstance *Logger
	globalMu       sync.RWMutex
)

func getFileWriteSyncer(fileConfig *config.FileConfig, fileName string) zapcore.WriteSyncer {
	lw := &lumberjack.Logger{
		Filename:   fileName,
		MaxSize:    fileConfig.MaxSize, // megabytes
		MaxBackups: fileConfig.MaxBackups,
		MaxAge:     fileConfig.MaxAge,   // days
		Compress:   fileConfig.Compress, // disabled by default
	}
	return zapcore.AddSync(newDailyRotateWriter(lw, fileConfig.RotateDaily))
}

func NewLogger(config *config.LogConfig) *Logger {
	encoderConfig := zap.NewProductionEncoderConfig()
	encoderConfig.EncodeTime = zapcore.ISO8601TimeEncoder
	encoderConfig.LevelKey = "level"
	if !config.ShowTimestamp {
		encoderConfig.TimeKey = "" // 不打印 timestamp
	} else {
		encoderConfig.TimeKey = "timestamp"
	}
	if !config.ShowCaller {
		encoderConfig.CallerKey = "" // 如果也不想要 caller，可以去掉
	}

	// Console/stdout must always emit single-line JSON so Loki `| json` can parse
	// plugin_id/request_id/trace_id fields deterministically.
	encoder := zapcore.NewJSONEncoder(encoderConfig)

	var cores []zapcore.Core
	var loki, otlp *writer.HTTPWriter

	// Console 日志
	if config.Console {
		consoleCore := zapcore.NewCore(encoder, runtimebuffer.NewTeeWriteSyncer(zapcore.AddSync(os.Stdout)), config.ParseLogLevel())
		cores = append(cores, consoleCore)
	}

	// 文件日志
	if config.File.Enable {
		if config.File.InfoFilePath == "" {
			config.File.InfoFilePath = "logs/info.log"
		}
		utils.EnsureFileExists(config.File.InfoFilePath)
		if config.File.ErrorFilePath == "" {
			config.File.ErrorFilePath = "logs/error.log"
		}
		utils.EnsureFileExists(config.File.ErrorFilePath)

		// Legacy file output starts at Info even when console debug is enabled.
		minimum := config.ParseLogLevel()
		if len(config.Drivers) == 0 && minimum < zapcore.InfoLevel {
			minimum = zapcore.InfoLevel
		}
		infoLevelEnabler := zap.LevelEnablerFunc(func(lvl zapcore.Level) bool {
			return lvl >= minimum && lvl < zapcore.ErrorLevel
		})
		infoFileCore := zapcore.NewCore(encoder, getFileWriteSyncer(&config.File, config.File.InfoFilePath), infoLevelEnabler)
		cores = append(cores, infoFileCore)
		pluginInfoCore := zapcore.NewCore(encoder, newPluginRouterWriter("info", &config.File), infoLevelEnabler)
		cores = append(cores, pluginInfoCore)

		// 只记录 Error 及以上级别的日志
		errorLevelEnabler := zap.LevelEnablerFunc(func(lvl zapcore.Level) bool {
			return lvl >= minimum && lvl >= zapcore.ErrorLevel
		})
		errorFileCore := zapcore.NewCore(encoder, getFileWriteSyncer(&config.File, config.File.ErrorFilePath), errorLevelEnabler)
		cores = append(cores, errorFileCore)
		pluginErrorCore := zapcore.NewCore(encoder, newPluginRouterWriter("error", &config.File), errorLevelEnabler)
		cores = append(cores, pluginErrorCore)
	}

	// Loki 日志
	if config.Loki.Enable {
		loki = writer.NewLokiWriter(&config.Loki)
		lokiCore := zapcore.NewCore(encoder, loki, config.ParseLogLevel())
		cores = append(cores, lokiCore)
	}

	if config.HasDriver("otlp") {
		otlp = writer.NewOTLPWriter(config.OTLP)
		var sink zapcore.WriteSyncer = otlp
		if !config.Console {
			sink = runtimebuffer.NewTeeWriteSyncer(otlp)
		}
		cores = append(cores, zapcore.NewCore(encoder, sink, config.ParseLogLevel()))
	}
	// 组合多个日志 Core
	core := zapcore.NewTee(cores...)

	// 创建 Logger
	logger := zap.New(core, zap.AddCaller(), zap.AddStacktrace(zapcore.ErrorLevel))

	return &Logger{
		driver: logger,
		config: *config,
		loki:   loki,
		otlp:   otlp,
	}
}

func GetLogger(c *config.LogConfig) *Logger {
	if c == nil {
		c = &config.LogConfig{
			Level:         "debug",
			Console:       true,
			UseJsonFormat: false,
			File: config.FileConfig{
				Enable: false,
			},
			Loki: config.LokiConfig{
				Enable: false,
			},
			HttpDebug: true,
			Debug:     true,
		}
	}

	once.Do(func() {
		// 仅在第一次调用时初始化
		instance = NewLogger(c)
	})
	return instance
}

func (l *Logger) WithContext(ctx context.Context) *Logger {
	// 从 context 中提取常用的字段
	fields := l.extractFieldsFromContext(ctx)
	if len(fields) > 0 {
		// 创建一个带有 context 字段的新 logger
		return &Logger{
			driver: l.driver.With(fields...),
			config: l.config,
			loki:   l.loki,
			otlp:   l.otlp,
		}
	}
	return l
}

// extractFieldsFromContext 从 context 中提取日志字段
func (l *Logger) extractFieldsFromContext(ctx context.Context) []zap.Field {
	var fields []zap.Field

	if ctx == nil {
		return fields
	}

	// 提取请求ID
	if requestID := ctx.Value("request_id"); requestID != nil {
		if id, ok := requestID.(string); ok && id != "" {
			fields = append(fields, zap.String("request_id", id))
		}
	}

	// 提取用户ID
	if userID := ctx.Value("user_id"); userID != nil {
		if id, ok := userID.(string); ok && id != "" {
			fields = append(fields, zap.String("user_id", id))
		}
	}

	// 提取会话ID
	if sessionID := ctx.Value("session_id"); sessionID != nil {
		if id, ok := sessionID.(string); ok && id != "" {
			fields = append(fields, zap.String("session_id", id))
		}
	}

	// 提取跟踪ID
	if traceID := ctx.Value("trace_id"); traceID != nil {
		if id, ok := traceID.(string); ok && id != "" {
			fields = append(fields, zap.String("trace_id", id))
		}
	}

	// 提取操作名称
	if operation := ctx.Value("operation"); operation != nil {
		if op, ok := operation.(string); ok && op != "" {
			fields = append(fields, zap.String("operation", op))
		}
	}

	// 提取租户与插件维度
	if tenantUUID := ctx.Value("tenant_uuid"); tenantUUID != nil {
		if v, ok := tenantUUID.(string); ok && v != "" {
			fields = append(fields, zap.String("tenant_uuid", v))
		}
	}
	if pluginID := ctx.Value("plugin_id"); pluginID != nil {
		if v, ok := pluginID.(string); ok && v != "" {
			fields = append(fields, zap.String("plugin_id", v))
		}
	}
	if messageID := ctx.Value("message_id"); messageID != nil {
		if v, ok := messageID.(string); ok && v != "" {
			fields = append(fields, zap.String("message_id", v))
		}
	}

	// 提取附加业务字段（高基数字段请放这里，不要进 Loki labels）
	if raw := ctx.Value(contextLogFieldsKey); raw != nil {
		if extra, ok := raw.(map[string]interface{}); ok {
			fields = append(fields, toZapFields(extra)...)
		}
	}

	return fields
}

func toZapFields(in map[string]interface{}) []zap.Field {
	if len(in) == 0 {
		return nil
	}
	keys := make([]string, 0, len(in))
	for k := range in {
		if strings.TrimSpace(k) == "" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]zap.Field, 0, len(keys))
	for _, k := range keys {
		v := in[k]
		switch vv := v.(type) {
		case string:
			out = append(out, zap.String(k, vv))
		case bool:
			out = append(out, zap.Bool(k, vv))
		case int:
			out = append(out, zap.Int(k, vv))
		case int32:
			out = append(out, zap.Int32(k, vv))
		case int64:
			out = append(out, zap.Int64(k, vv))
		case uint:
			out = append(out, zap.Uint(k, vv))
		case uint32:
			out = append(out, zap.Uint32(k, vv))
		case uint64:
			out = append(out, zap.Uint64(k, vv))
		case float32:
			out = append(out, zap.Float32(k, vv))
		case float64:
			out = append(out, zap.Float64(k, vv))
		default:
			out = append(out, zap.Any(k, vv))
		}
	}
	return out
}

// PrettyJson 美化 JSON 输出
func (l *Logger) PrettyJson(data interface{}) (string, error) {
	// 使用 json.MarshalIndent 替代 bytes.Buffer 方式
	jsonBytes, err := json.MarshalIndent(data, "", "\t")
	if err != nil {
		return "", err
	}
	return string(jsonBytes), nil
}

// formatMessage 格式化消息，支持结构化数据的美化输出
func (l *Logger) formatMessage(format string, args ...interface{}) string {
	// 如果只有一个参数且是结构体或复杂对象，尝试美化 JSON 输出
	if len(args) == 1 && l.shouldPrettyPrint(format, args[0]) {
		if prettyJson, err := l.PrettyJson(args[0]); err == nil {
			// 移除末尾的换行符
			prettyJson = strings.TrimSuffix(prettyJson, "\n")

			// 直接替换格式字符串，统一由 logger sink 输出（console/file/loki）
			if strings.Contains(format, "%+v") {
				return strings.ReplaceAll(format, "%+v", "\n"+prettyJson)
			}
			if strings.Contains(format, "%v") {
				return strings.ReplaceAll(format, "%v", "\n"+prettyJson)
			}
		}
	}

	// 默认使用标准格式化
	return fmt.Sprintf(format, args...)
}

// shouldPrettyPrint 判断是否应该进行美化输出
func (l *Logger) shouldPrettyPrint(format string, arg interface{}) bool {
	// 检查格式字符串是否包含 %+v 或 %v
	if !strings.Contains(format, "%+v") && !strings.Contains(format, "%v") {
		return false
	}

	// 检查参数类型
	if arg == nil {
		return false
	}

	v := reflect.ValueOf(arg)
	switch v.Kind() {
	case reflect.Struct, reflect.Map, reflect.Slice, reflect.Array:
		return true
	case reflect.Ptr:
		if v.IsNil() {
			return false
		}
		elem := v.Elem()
		return elem.Kind() == reflect.Struct || elem.Kind() == reflect.Map ||
			elem.Kind() == reflect.Slice || elem.Kind() == reflect.Array
	default:
		return false
	}
}

// Info 输出 Info 日志 - 支持 context 作为第一个参数
func (l *Logger) Info(ctx context.Context, msg string, fields ...zap.Field) {
	l.WithContext(ctx).driver.Info(msg, fields...)
}

// Error 输出 Error 日志 - 支持 context 作为第一个参数
func (l *Logger) Error(ctx context.Context, msg string, fields ...zap.Field) {
	l.WithContext(ctx).driver.Error(msg, fields...)
}

// Debug 输出 Debug 日志 - 支持 context 作为第一个参数
func (l *Logger) Debug(ctx context.Context, msg string, fields ...zap.Field) {
	l.WithContext(ctx).driver.Debug(msg, fields...)
}

// Warn 输出 Warn 日志 - 支持 context 作为第一个参数
func (l *Logger) Warn(ctx context.Context, msg string, fields ...zap.Field) {
	l.WithContext(ctx).driver.Warn(msg, fields...)
}

// InfoF 格式化后输出 Info 日志 - 支持 context 作为第一个参数
func (l *Logger) InfoF(ctx context.Context, format string, args ...interface{}) {
	message := l.formatMessage(format, args...)
	if message != "" {
		l.WithContext(ctx).driver.Info(message)
	}
}

// ErrorF 格式化后输出 Error 日志 - 支持 context 作为第一个参数
func (l *Logger) ErrorF(ctx context.Context, format string, args ...interface{}) {
	message := l.formatMessage(format, args...)
	if message != "" {
		l.WithContext(ctx).driver.Error(message)
	}
}

// DebugF 格式化后输出 Debug 日志 - 支持 context 作为第一个参数
func (l *Logger) DebugF(ctx context.Context, format string, args ...interface{}) {
	message := l.formatMessage(format, args...)
	if message != "" {
		l.WithContext(ctx).driver.Debug(message)
	}
}

// WarnF 格式化后输出 Warn 日志 - 支持 context 作为第一个参数
func (l *Logger) WarnF(ctx context.Context, format string, args ...interface{}) {
	message := l.formatMessage(format, args...)
	if message != "" {
		l.WithContext(ctx).driver.Warn(message)
	}
}

// InitGlobalLogger 初始化全局Logger实例
func InitGlobalLogger(config *config.LogConfig) {
	next := NewLogger(config)
	globalMu.Lock()
	prev := globalInstance
	globalInstance = next
	globalMu.Unlock()
	if prev != nil && prev.driver != nil {
		_ = prev.Close()
	}
}

// Close 释放普通日志异步交付 worker；网络不可用不会无限阻止退出。
func (l *Logger) Close() error {
	var err error
	if l.otlp != nil {
		err = l.otlp.Close()
	}
	if l.loki != nil || l.otlp != nil {
		if l.loki != nil {
			err = errors.Join(err, l.loki.Close())
		}
		// 文件写入已同步落到各自 writer；Zap Sync 也使其他缓冲出口收尾。
		if l.driver != nil {
			_ = l.driver.Sync()
		}
		return err
	}
	if l.driver != nil {
		return l.driver.Sync()
	}
	return nil
}

// CloseGlobalLogger 在进程退出时有界收尾。
func CloseGlobalLogger() error { return GetGlobalLogger().Close() }

// LokiDeliveryStatus 供 Root 监控读取，不包含出口地址或日志内容。
func LokiDeliveryStatus() *writer.LokiDeliveryStats {
	globalMu.RLock()
	l := globalInstance
	globalMu.RUnlock()
	if l == nil || l.loki == nil {
		return nil
	}
	s := l.loki.Stats()
	return &s
}

// GetGlobalLogger 获取全局Logger实例
func GetGlobalLogger() *Logger {
	globalMu.RLock()
	current := globalInstance
	globalMu.RUnlock()
	if current != nil {
		return current
	}

	globalMu.Lock()
	defer globalMu.Unlock()
	if globalInstance == nil {
		// 如果没有初始化，使用默认配置
		globalInstance = NewLogger(&config.LogConfig{
			Level:         "debug",
			Console:       true,
			UseJsonFormat: false,
			File: config.FileConfig{
				Enable: false,
			},
			Loki: config.LokiConfig{
				Enable: false,
			},
			HttpDebug: true,
			Debug:     true,
		})
	}
	return globalInstance
}

func GlobalConsoleEnabled() bool {
	globalMu.RLock()
	defer globalMu.RUnlock()
	if globalInstance == nil {
		return true
	}
	return globalInstance.config.Console
}

// 全局便捷函数 - 支持 context 作为第一个参数

// Info 全局Info日志
func Info(ctx context.Context, msg string, fields ...zap.Field) {
	GetGlobalLogger().Info(ctx, msg, fields...)
}

// Error 全局Error日志
func Error(ctx context.Context, msg string, fields ...zap.Field) {
	GetGlobalLogger().Error(ctx, msg, fields...)
}

// Debug 全局Debug日志
func Debug(ctx context.Context, msg string, fields ...zap.Field) {
	GetGlobalLogger().Debug(ctx, msg, fields...)
}

// Warn 全局Warn日志
func Warn(ctx context.Context, msg string, fields ...zap.Field) {
	GetGlobalLogger().Warn(ctx, msg, fields...)
}

// InfoF 全局格式化Info日志
func InfoF(ctx context.Context, format string, args ...interface{}) {
	GetGlobalLogger().InfoF(ctx, format, args...)
}

// ErrorF 全局格式化Error日志
func ErrorF(ctx context.Context, format string, args ...interface{}) {
	GetGlobalLogger().ErrorF(ctx, format, args...)
}

// DebugF 全局格式化Debug日志
func DebugF(ctx context.Context, format string, args ...interface{}) {
	GetGlobalLogger().DebugF(ctx, format, args...)
}

// WarnF 全局格式化Warn日志
func WarnF(ctx context.Context, format string, args ...interface{}) {
	GetGlobalLogger().WarnF(ctx, format, args...)
}

func OTLPDeliveryStatus() *writer.HTTPDeliveryStats {
	globalMu.RLock()
	l := globalInstance
	globalMu.RUnlock()
	if l == nil || l.otlp == nil {
		return nil
	}
	status := l.otlp.Stats()
	return &status
}
