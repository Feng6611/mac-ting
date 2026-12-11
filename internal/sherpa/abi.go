//go:build darwin && (arm64 || amd64)

package sherpa

// These layouts mirror sherpa-onnx v2.0.4 c-api.h on Darwin LP64.
// Keep unused fields: the C API reads the complete nested configs.
type featureConfig struct {
	sampleRate int32
	featureDim int32
}

type offlineTransducerModelConfig struct {
	encoder *byte
	decoder *byte
	joiner  *byte
}

type offlineParaformerModelConfig struct {
	model *byte
}

type offlineNemoEncDecCtcModelConfig struct {
	model *byte
}

type offlineWhisperModelConfig struct {
	encoder                 *byte
	decoder                 *byte
	language                *byte
	task                    *byte
	tailPaddings            int32
	enableTokenTimestamps   int32
	enableSegmentTimestamps int32
}

type offlineTdnnModelConfig struct {
	model *byte
}

type offlineSenseVoiceModelConfig struct {
	model    *byte
	language *byte
	useItn   int32
}

type offlineMoonshineModelConfig struct {
	preprocessor    *byte
	encoder         *byte
	uncachedDecoder *byte
	cachedDecoder   *byte
	mergedDecoder   *byte
}

type offlineFireRedAsrModelConfig struct {
	encoder *byte
	decoder *byte
}

type offlineDolphinModelConfig struct {
	model *byte
}

type offlineZipformerCtcModelConfig struct {
	model *byte
}

type offlineCanaryModelConfig struct {
	encoder *byte
	decoder *byte
	srcLang *byte
	tgtLang *byte
	usePnc  int32
}

type offlineWenetCtcModelConfig struct {
	model *byte
}

type offlineOmnilingualAsrCtcModelConfig struct {
	model *byte
}

type offlineMedAsrCtcModelConfig struct {
	model *byte
}

type offlineFunASRNanoModelConfig struct {
	encoderAdaptor *byte
	llm            *byte
	embedding      *byte
	tokenizer      *byte
	systemPrompt   *byte
	userPrompt     *byte
	maxNewTokens   int32
	temperature    float32
	topP           float32
	seed           int32
	language       *byte
	itn            int32
	hotwords       *byte
}

type offlineFireRedAsrCtcModelConfig struct {
	model *byte
}

type offlineQwen3ASRModelConfig struct {
	convFrontend *byte
	encoder      *byte
	decoder      *byte
	tokenizer    *byte
	maxTotalLen  int32
	maxNewTokens int32
	temperature  float32
	topP         float32
	seed         int32
	hotwords     *byte
}

type offlineCohereTranscribeModelConfig struct {
	encoder  *byte
	decoder  *byte
	language *byte
	usePunct int32
	useItn   int32
}

type offlineW2vBertCtcModelConfig struct {
	model *byte
}

type kaldiModelConfig struct {
	modelDir *byte
}

type offlineModelConfig struct {
	transducer       offlineTransducerModelConfig
	paraformer       offlineParaformerModelConfig
	nemoCtc          offlineNemoEncDecCtcModelConfig
	whisper          offlineWhisperModelConfig
	tdnn             offlineTdnnModelConfig
	tokens           *byte
	numThreads       int32
	debug            int32
	provider         *byte
	modelType        *byte
	modelingUnit     *byte
	bpeVocab         *byte
	telespeechCtc    *byte
	senseVoice       offlineSenseVoiceModelConfig
	moonshine        offlineMoonshineModelConfig
	fireRedAsr       offlineFireRedAsrModelConfig
	dolphin          offlineDolphinModelConfig
	zipformerCtc     offlineZipformerCtcModelConfig
	canary           offlineCanaryModelConfig
	wenetCtc         offlineWenetCtcModelConfig
	omnilingual      offlineOmnilingualAsrCtcModelConfig
	medasr           offlineMedAsrCtcModelConfig
	funasrNano       offlineFunASRNanoModelConfig
	fireRedAsrCtc    offlineFireRedAsrCtcModelConfig
	qwen3Asr         offlineQwen3ASRModelConfig
	cohereTranscribe offlineCohereTranscribeModelConfig
	w2vBertCtc       offlineW2vBertCtcModelConfig
	kaldi            kaldiModelConfig
}

type offlineLMConfig struct {
	model *byte
	scale float32
}

type homophoneReplacerConfig struct {
	dictDir  *byte
	lexicon  *byte
	ruleFsts *byte
}

type offlineCtcFstDecoderConfig struct {
	graph     *byte
	maxActive int32
}

type offlineRecognizerConfig struct {
	featConfig          featureConfig
	modelConfig         offlineModelConfig
	lmConfig            offlineLMConfig
	decodingMethod      *byte
	maxActivePaths      int32
	hotwordsFile        *byte
	hotwordsScore       float32
	ruleFsts            *byte
	ruleFars            *byte
	blankPenalty        float32
	hr                  homophoneReplacerConfig
	ctcFstDecoderConfig offlineCtcFstDecoderConfig
}

type sileroVadModelConfig struct {
	model              *byte
	threshold          float32
	minSilenceDuration float32
	minSpeechDuration  float32
	windowSize         int32
	maxSpeechDuration  float32
}

type tenVadModelConfig struct {
	model              *byte
	threshold          float32
	minSilenceDuration float32
	minSpeechDuration  float32
	windowSize         int32
	maxSpeechDuration  float32
}

type vadModelConfig struct {
	sileroVad  sileroVadModelConfig
	sampleRate int32
	numThreads int32
	provider   *byte
	debug      int32
	tenVad     tenVadModelConfig
}

type speechSegment struct {
	start   int64
	samples *float32
	n       int32
}

type offlineRecognizerResult struct {
	text              *byte
	timestamps        *float32
	count             int32
	tokens            *byte
	tokensArr         **byte
	json              *byte
	lang              *byte
	emotion           *byte
	event             *byte
	durations         *float32
	ysLogProbs        *float32
	segmentTimestamps *float32
	segmentDurations  *float32
	segmentTexts      *byte
	segmentTextsArr   **byte
	segmentCount      int32
}

type offlinePunctuationConfig struct {
	ctTransformer *byte
	numThreads    int32
	debug         int32
	provider      *byte
}
