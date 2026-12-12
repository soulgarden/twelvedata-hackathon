package service

// Twelve Data values keys in declared order (docs/indicator-research.md).
// Single-line indicators use the method name except maxindex and minindex.
var outputKeys = map[string][]string{
	"aroon":                        {"aroon_down", "aroon_up"},
	"bbands":                       {"upper_band", "middle_band", "lower_band"},
	"heikinashicandles":            {"heikinhighs", "heikinopens", "heikincloses", "heikinlows"},
	"ht_phasor":                    {"in_phase", "quadrature"},
	"ht_sine":                      {"ht_sine", "ht_leadsine"},
	"ichimoku":                     {"tenkan_sen", "kijun_sen", "senkou_span_a", "senkou_span_b", "chikou_span"},
	"keltner":                      {"upper_line", "middle_line", "lower_line"},
	"kst":                          {"kst", "kst_signal"},
	"macd":                         {"macd", "macd_signal", "macd_hist"},
	"macd_slope":                   {"macd_slope", "macd_signal_slope", "macd_hist_slope"},
	"macdext":                      {"macd", "macd_signal", "macd_hist"},
	"mama":                         {"mama", "fama"},
	"maxindex":                     {"maxidx"},
	"minindex":                     {"minidx"},
	"minmax":                       {"min", "max"},
	"minmaxindex":                  {"minidx", "maxidx"},
	"pivot_points_hl":              {"pivot_point_h", "pivot_point_l"},
	"stoch":                        {"slow_k", "slow_d"},
	"stochf":                       {"fast_k", "fast_d"},
	"stochrsi":                     {"k", "d"},
	"supertrend_heikinashicandles": {"supertrend", "heikinhighs", "heikinopens", "heikincloses", "heikinlows"},
	"vwap":                         {"vwap_lower", "vwap", "vwap_upper"},
}

// Only these method/parameter pairs specify a 1–800 range. In particular
// signal_period has no confirmed upper bound.
var periodLimits = map[string][]string{
	"atr_time_period":        {"keltner"},
	"base_line_period":       {"ichimoku"},
	"conversion_line_period": {"ichimoku"},
	"d_period":               {"stochrsi"},
	"fast_d_period":          {"stochf"},
	"fast_k_period":          {"stoch", "stochf"},
	"fast_period":            {"adosc", "apo", "macd", "macd_slope", "macdext", "ppo"},
	"k_period":               {"stochrsi"},
	"lagging_span_period":    {"ichimoku"},
	"leading_span_b_period":  {"ichimoku"},
	"long_roc_period":        {"coppock"},
	"percent_rank_period":    {"crsi"},
	"period":                 {"supertrend", "supertrend_heikinashicandles"},
	"rsi_length":             {"stochrsi"},
	"rsi_period":             {"crsi"},
	"short_roc_period":       {"coppock"},
	"slow_d_period":          {"stoch"},
	"slow_k_period":          {"stoch"},
	"slow_period":            {"adosc", "apo", "macd", "macd_slope", "macdext", "ppo"},
	"stoch_length":           {"stochrsi"},
	"time_period": {"adx", "adxr", "aroon", "aroonosc", "atr", "avg", "bbands", "beta",
		"cci", "cmo", "correl", "dema", "dpo", "dx", "ema", "kama",
		"keltner", "linearreg", "linearregangle", "linearregintercept", "linearregslope", "ma", "macd_slope", "max",
		"maxindex", "mcginley_dynamic", "mfi", "midpoint", "midprice", "min", "minindex", "minmax",
		"minmaxindex", "minus_di", "minus_dm", "mom", "natr", "percent_b", "pivot_points_hl", "plus_di",
		"plus_dm", "roc", "rocp", "rocr", "rocr100", "rsi", "rvol", "sma",
		"stddev", "sum", "t3ma", "trima", "tsf", "var", "willr", "wma"},
	"time_period_1":  {"ultosc"},
	"time_period_2":  {"ultosc"},
	"time_period_3":  {"ultosc"},
	"up_down_length": {"crsi"},
	"wma_period":     {"coppock"},
}

var singleOutput = []string{"ad", "add", "adosc", "adx", "adxr", "apo", "aroonosc", "atr",
	"avg", "avgprice", "beta", "bop", "cci", "ceil", "cmo", "coppock",
	"correl", "crsi", "dema", "div", "dpo", "dx", "ema", "exp",
	"floor", "hlc3", "ht_dcperiod", "ht_dcphase", "ht_trendline", "ht_trendmode", "kama", "linearreg",
	"linearregangle", "linearregintercept", "linearregslope", "ln", "log10", "ma", "max", "mcginley_dynamic",
	"medprice", "mfi", "midpoint", "midprice", "min", "minus_di", "minus_dm", "mom",
	"mult", "natr", "obv", "percent_b", "plus_di", "plus_dm", "ppo", "roc",
	"rocp", "rocr", "rocr100", "rsi", "rvol", "sar", "sarext", "sma",
	"sqrt", "stddev", "sub", "sum", "supertrend", "t3ma", "tema", "trange",
	"trima", "tsf", "typprice", "ultosc", "var", "wclprice", "willr", "wma"}

var engineParameters = []string{"symbol", "isin", "figi", "cusip", "outputsize", "exchange", "mic_code", "country", "type", "timezone", "start_date", "end_date",
	"date", "order", "prepost", "format", "delimiter", "dp", "previous_close", "adjust", "include_ohlc", "apikey", "api_key", "api-key", "access_token", "authorization"}

// The validation tags and messages below are fixed metadata. Calculation
// parameters absent from this catalog are preserved as extensions.
type parameterRule struct {
	tags   string
	reason string
}

var (
	period        = parameterRule{integerTag + ",gt=0", "expected a positive integer"}
	boundedPeriod = parameterRule{integerTag + ",gte=1,lte=800", "expected an integer from 1 to 800"}
	numeric       = parameterRule{finiteTag, "expected a finite number"}
	boolean       = parameterRule{boolTag, "expected a boolean"}
	priceSeries   = parameterRule{textTag + ",oneof=open high low close", "expected open, high, low or close"}
	dailySeries   = parameterRule{textTag + ",oneof=open high low close volume", "expected open, high, low, close or volume"}
	movingAverage = parameterRule{textTag + ",oneof=SMA EMA WMA DEMA TEMA TRIMA KAMA MAMA T3MA", "expected a moving average type such as SMA or EMA"}
)

var seriesKeys = []string{"series_type", "series_type_1", "series_type_2"}

var parameterRules = map[string]parameterRule{
	"signal_period": period, keySDPeriod: period,
	"sma_period_1": period, "sma_period_2": period, "sma_period_3": period, "sma_period_4": period,
	"roc_period_1": period, "roc_period_2": period, "roc_period_3": period, "roc_period_4": period,
	"ma_type": movingAverage, "fast_ma_type": movingAverage, "slow_ma_type": movingAverage, "signal_ma_type": movingAverage,
	"fast_dma_type": movingAverage, "slow_dma_type": movingAverage, "slow_kma_type": movingAverage,
	keySD:        {finiteTag + ",gt=0", "expected a positive number"},
	"v_factor":   {finiteTag + ",gte=0," + atMostOneTag, "expected a number between 0 and 1"},
	"multiplier": {integerTag, "expected an integer"},
	"centered":   boolean, "include_ahead_span_period": boolean,
	"acceleration": numeric, "acceleration_limit_long": numeric, "acceleration_limit_short": numeric,
	"acceleration_long": numeric, "acceleration_max_long": numeric, "acceleration_max_short": numeric,
	"acceleration_short": numeric, "fast_limit": numeric, "maximum": numeric, "offset_on_reverse": numeric,
	"slow_limit": numeric, "start_value": numeric,
}
