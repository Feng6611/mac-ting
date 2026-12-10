package ui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"ting/internal/model"
)

const (
	appTitle = "听录"

	// Menus
	mFile          = "文件"
	mImportFiles   = "导入音频文件…"
	mImportFolder  = "导入文件夹…"
	mNewProject    = "新建调研项目…"
	mExport        = "导出逐字稿…"
	mModels        = "本地模型管理…"
	mPlayback      = "播放"
	mPlayPause     = "播放 / 暂停"
	mSeekBack      = "快退 5 秒"
	mSeekForward   = "快进 5 秒"
	mLoopSegment   = "单句循环"
	mFollowPlay    = "跟随播放滚动"
	mMarkReviewed  = "标记为已校对"
	mUnmarkReview  = "取消已校对标记"
	mUndo          = "撤销"
	mRedo          = "重做"
	mFind          = "搜索逐字稿"

	// Sidebar
	sSidebarLabel    = "录音库"
	sProjects        = "调研项目"
	sAllRecordings   = "全部录音"
	sNewProjectBtn   = "新建项目"
	sRecordings      = "录音列表"
	sNoRecordings    = "暂无录音"
	sDropHintShort   = "拖入音频或点击导入"
	sCtxTranscribe   = "开始转写"
	sCtxRename       = "重命名录音…"
	sCtxDelete       = "删除录音"
	sModelReadyFmt   = "本地模型：%d/%d 已就绪"
	sModelNoneReady  = "尚未下载本地模型"

	// Toolbar & Search
	sImportFilesBtn  = "导入文件"
	sImportFolderBtn = "导入文件夹"
	sSearchPlaceholder = "搜索逐字稿内容…"
	sStartTranscribe = "开始转写"
	sRetranscribe    = "重跑转写"
	sExportBtn       = "导出"
	sModelsBtn       = "模型"
	sSearchResults   = "跨录音检索结果"
	sSearchEmpty     = "未找到匹配的逐字稿内容"
	sClearSearch     = "清除"

	// Workspace & Player
	sWelcomeTitle    = "本地中文调研听录"
	sWelcomeSubtitle = "拖入手机、录音笔或会议导出的音视频文件，全程本地离线转写与音文校对。"
	sWelcomeSupport  = "支持 .m4a / .mp3 / .wav / .flac / .amr / .mp4 / .mov 等常见格式，兼容 Apple Silicon 与 Intel Mac。"
	sSpeedLabel      = "倍速"
	sLoopLabel       = "单句循环"
	sFollowLabel     = "跟随播放"
	sReviewedDone    = "已校对"
	sMarkReviewBtn   = "标为已校对"
	sNotePlaceholder = "添加本条录音的调研备注（受访者背景、访谈地点等）…"

	// Transcript & Proofreading
	sImportingTitle    = "正在处理音频文件"
	sImportingDesc     = "使用本机 ffmpeg 转换为 16kHz 标准音频并提取波形，马上就好…"
	sFailedTitle       = "处理失败"
	sUntranscribedHead = "音频已就绪，选择本地模型即可开始离线转写"
	sUntranscribedSub  = "支持对同一条录音用多个本地模型分别转写并保留全部版本，方便横向对比。"
	sNeedModelFirst    = "当前所选模型尚未下载，请先打开「本地模型管理」完成一键下载。"
	sOpenModelsBtn     = "打开模型管理"
	sTranscribingLabel = "本地离线转写中"
	sQueuedLabel       = "排队等待转写…"
	sCancelBtn         = "取消"
	sFilterAll         = "全部"
	sFilterHighlighted = "重点"
	sFilterEdited      = "已修订"
	sEditedBadge       = "已修订"
	sRevertOriginal    = "恢复原稿"
	sSaveBtn           = "保存"
	sEditHint          = "点击任意段落即可行内修订错字，⌘Enter 保存，Esc 取消"
	sSegNotePlace      = "补充本句调研批注（可选）…"
	sDeleteVersion     = "删除此版本"
	sNoFilterMatches   = "当前筛选条件下没有句段"

	// Dialogs & Panels
	sModelsTitle       = "本地中文模型管理"
	sModelsDesc        = "基于 sherpa-onnx 纯离线运行，同时兼容 Apple Silicon 与 Intel Mac。"
	sEnvSection        = "本机运行环境"
	sMirrorLabel       = "下载镜像前缀（可选）"
	sMirrorPlaceholder = "留空直连 GitHub，或填 https://gh-proxy.com/"
	sMirrorDirect      = "直连 GitHub"
	sMirrorGhProxy     = "使用镜像加速"
	sDownloadBtn       = "下载模型"
	sInstalledBadge    = "已就绪"
	sNotInstalledBadge = "未下载"
	sRecommendedBadge  = "推荐"
	sIntelReadyBadge   = "兼容 Intel / M芯片"
	sDeleteModelBtn    = "删除权重"
	sCloseBtn          = "关闭"

	sExportTitle       = "导出与二次处理"
	sExportFormatLabel = "导出格式"
	sExportHighlight   = "仅导出星标重点句"
	sExportNotes       = "包含句段批注"
	sExportPreview     = "内容预览"
	sCopyClipboardBtn  = "复制到剪贴板"
	sSaveFileBtn       = "保存为文件…"
	sBatchExportBtn    = "批量导出当前项目…"
	sCopiedToast       = "已复制到剪贴板"
	sSavedToastFmt     = "已导出至 %s"
	sBatchExportFmt    = "已批量导出 %d 条录音"

	sNewProjectTitle   = "新建调研项目"
	sNewProjectPlace   = "例如：社区养老访谈、商圈商户调研"
	sCreateBtn         = "创建"
	sRenameRecTitle    = "重命名录音"
	sRenameRecPlace    = "输入新的录音标题"
	sConfirmBtn        = "确定"

	// Native file dialog titles
	sOpenFilesTitle  = "选择要导入的音视频文件"
	sOpenFolderTitle = "选择包含调研录音的文件夹"
	sSaveDialogTitle = "导出逐字稿"
	sBatchDirTitle   = "选择批量导出目录"
)

func statusLabel(st model.RecordingStatus, progress int) string {
	switch st {
	case model.StatusImporting:
		return "导入中"
	case model.StatusImported:
		return "待转写"
	case model.StatusQueued:
		return "排队中"
	case model.StatusTranscribing:
		if progress > 0 {
			return fmt.Sprintf("转写中 %d%%", progress)
		}
		return "转写中"
	case model.StatusReady:
		return "已转写"
	case model.StatusReviewed:
		return "已校对"
	case model.StatusFailed:
		return "失败"
	default:
		return string(st)
	}
}

func formatMMSS(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	totalSec := ms / 1000
	h := totalSec / 3600
	m := (totalSec % 3600) / 60
	s := totalSec % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%02d:%02d", m, s)
}

func formatBytes(n int64) string {
	if n <= 0 {
		return "0 MB"
	}
	mb := float64(n) / (1024 * 1024)
	if mb >= 1024 {
		return fmt.Sprintf("%.1f GB", mb/1024)
	}
	return fmt.Sprintf("%.0f MB", mb)
}

func formatElapsed(ms int64) string {
	if ms <= 0 {
		return ""
	}
	if ms < 1000 {
		return fmt.Sprintf("%dms", ms)
	}
	sec := float64(ms) / 1000.0
	if sec < 60 {
		return fmt.Sprintf("%.1f秒", sec)
	}
	m := int(sec) / 60
	s := int(sec) % 60
	return fmt.Sprintf("%d分%02d秒", m, s)
}

func countTranscriptChars(segs []model.Segment) int {
	total := 0
	for _, seg := range segs {
		total += utf8.RuneCountInString(strings.TrimSpace(seg.EffectiveText()))
	}
	return total
}

func exportFormatLabel(f model.ExportFormat) string {
	switch f {
	case model.ExportMarkdown:
		return "Markdown（带时间戳）"
	case model.ExportMarkdownPlain:
		return "Markdown（纯段落，适合发给 AI）"
	case model.ExportTXT:
		return "纯文本（TXT）"
	case model.ExportSRT:
		return "字幕文件（SRT）"
	case model.ExportJSON:
		return "结构化数据（JSON）"
	default:
		return string(f)
	}
}

func exportFormatExt(f model.ExportFormat) string {
	switch f {
	case model.ExportTXT:
		return "txt"
	case model.ExportSRT:
		return "srt"
	case model.ExportJSON:
		return "json"
	default:
		return "md"
	}
}
