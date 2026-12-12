package service

// Request controls belong to the engine even if a future catalog also
// lists one of them as a method parameter.
var engineParameters = []string{"symbol", "isin", "figi", "cusip", "outputsize", "exchange", "mic_code", "country", "type", "timezone", "start_date", "end_date",
	"date", "order", "prepost", "format", "delimiter", "dp", "previous_close", "adjust", "include_ohlc", "apikey", "api_key", "api-key", "access_token", "authorization"}

type parameterRule struct {
	tags   string
	reason string
}

var (
	period         = parameterRule{integerTag + ",gt=0", "expected a positive integer"}
	boundedPeriod  = parameterRule{integerTag + ",gte=1,lte=800", "expected an integer from 1 to 800"}
	numeric        = parameterRule{finiteTag, "expected a finite number"}
	boolean        = parameterRule{boolTag, "expected a boolean"}
	priceSeries    = parameterRule{textTag + ",oneof=open high low close", "expected open, high, low or close"}
	dailySeries    = parameterRule{textTag + ",oneof=open high low close volume", "expected open, high, low, close or volume"}
	movingAverage  = parameterRule{textTag + ",oneof=SMA EMA WMA DEMA TEMA TRIMA KAMA MAMA T3MA", "expected a moving average type such as SMA or EMA"}
	positiveNumber = parameterRule{finiteTag + ",gt=0", "expected a positive number"}
	unitFraction   = parameterRule{finiteTag + ",gte=0," + atMostOneTag, "expected a number between 0 and 1"}
	integer        = parameterRule{integerTag, "expected an integer"}
)

type parameters map[string]parameterRule

type indicatorDefinition struct {
	outputs []string
	params  parameters
}

var (
	seriesOnly   = parameters{"series_type": dailySeries}
	periodOnly   = parameters{"time_period": boundedPeriod}
	seriesPeriod = parameters{"series_type": dailySeries, "time_period": boundedPeriod}
	twoSeries    = parameters{"series_type_1": dailySeries, "series_type_2": dailySeries}
)

// Twelve Data snapshot, 2026-12-12 (docs/indicator-research.md).
// Output order follows x-order. Only calculation parameters are included.
// Keep unverified upper limits (e.g. signal_period) open. Fractional
// standard deviations are supported despite the documented BBANDS minimum.
var indicatorCatalog = map[string]indicatorDefinition{
	"ad":    {[]string{"ad"}, nil},
	"add":   {[]string{"add"}, twoSeries},
	"adosc": {[]string{"adosc"}, parameters{"fast_period": boundedPeriod, "slow_period": boundedPeriod}},
	"adx":   {[]string{"adx"}, periodOnly},
	"adxr":  {[]string{"adxr"}, periodOnly},
	"apo": {[]string{"apo"}, parameters{
		"series_type": dailySeries, "fast_period": boundedPeriod,
		"slow_period": boundedPeriod, "ma_type": movingAverage,
	}},
	"aroon":    {[]string{"aroon_down", "aroon_up"}, periodOnly},
	"aroonosc": {[]string{"aroonosc"}, periodOnly},
	"atr":      {[]string{"atr"}, periodOnly},
	"avg":      {[]string{"avg"}, seriesPeriod},
	"avgprice": {[]string{"avgprice"}, nil},
	"bbands": {[]string{"upper_band", "middle_band", "lower_band"}, parameters{
		"series_type": dailySeries, "time_period": boundedPeriod,
		"sd": positiveNumber, "ma_type": movingAverage,
	}},
	"beta": {[]string{"beta"}, parameters{
		"series_type_1": dailySeries, "series_type_2": dailySeries,
		"time_period": boundedPeriod,
	}},
	"bop":  {[]string{"bop"}, nil},
	"cci":  {[]string{"cci"}, periodOnly},
	"ceil": {[]string{"ceil"}, seriesOnly},
	"cmo":  {[]string{"cmo"}, seriesPeriod},
	"coppock": {[]string{"coppock"}, parameters{
		"series_type": dailySeries, "wma_period": boundedPeriod,
		"long_roc_period": boundedPeriod, "short_roc_period": boundedPeriod,
	}},
	"correl": {[]string{"correl"}, parameters{
		"series_type_1": dailySeries, "series_type_2": dailySeries,
		"time_period": boundedPeriod,
	}},
	"crsi": {[]string{"crsi"}, parameters{
		"series_type": dailySeries, "rsi_period": boundedPeriod,
		"up_down_length": boundedPeriod, "percent_rank_period": boundedPeriod,
	}},
	"dema": {[]string{"dema"}, seriesPeriod},
	"div":  {[]string{"div"}, twoSeries},
	"dpo": {[]string{"dpo"}, parameters{
		"series_type": dailySeries, "time_period": boundedPeriod,
		"centered": boolean,
	}},
	"dx":                {[]string{"dx"}, periodOnly},
	"ema":               {[]string{"ema"}, seriesPeriod},
	"exp":               {[]string{"exp"}, seriesOnly},
	"floor":             {[]string{"floor"}, seriesOnly},
	"heikinashicandles": {[]string{"heikinhighs", "heikinopens", "heikincloses", "heikinlows"}, nil},
	"hlc3":              {[]string{"hlc3"}, nil},
	"ht_dcperiod":       {[]string{"ht_dcperiod"}, seriesOnly},
	"ht_dcphase":        {[]string{"ht_dcphase"}, seriesOnly},
	"ht_phasor":         {[]string{"in_phase", "quadrature"}, seriesOnly},
	"ht_sine":           {[]string{"ht_sine", "ht_leadsine"}, seriesOnly},
	"ht_trendline":      {[]string{"ht_trendline"}, seriesOnly},
	"ht_trendmode":      {[]string{"ht_trendmode"}, seriesOnly},
	"ichimoku": {[]string{"tenkan_sen", "kijun_sen", "senkou_span_a", "senkou_span_b", "chikou_span"}, parameters{
		"conversion_line_period": boundedPeriod, "base_line_period": boundedPeriod,
		"leading_span_b_period": boundedPeriod, "lagging_span_period": boundedPeriod,
		"include_ahead_span_period": boolean,
	}},
	"kama": {[]string{"kama"}, seriesPeriod},
	"keltner": {[]string{"upper_line", "middle_line", "lower_line"}, parameters{
		"time_period": boundedPeriod, "atr_time_period": boundedPeriod,
		"multiplier": integer, "series_type": dailySeries,
		"ma_type": movingAverage,
	}},
	"kst": {[]string{"kst", "kst_signal"}, parameters{
		"roc_period_1": period, "roc_period_2": period,
		"roc_period_3": period, "roc_period_4": period,
		"sma_period_1": period, "sma_period_2": period,
		"sma_period_3": period, "sma_period_4": period,
		"signal_period": period,
	}},
	"linearreg":          {[]string{"linearreg"}, seriesPeriod},
	"linearregangle":     {[]string{"linearregangle"}, seriesPeriod},
	"linearregintercept": {[]string{"linearregintercept"}, seriesPeriod},
	"linearregslope":     {[]string{"linearregslope"}, seriesPeriod},
	"ln":                 {[]string{"ln"}, seriesOnly},
	"log10":              {[]string{"log10"}, seriesOnly},
	"ma": {[]string{"ma"}, parameters{
		"series_type": dailySeries, "time_period": boundedPeriod,
		"ma_type": movingAverage,
	}},
	"macd": {[]string{"macd", "macd_signal", "macd_hist"}, parameters{
		"series_type": dailySeries, "fast_period": boundedPeriod,
		"slow_period": boundedPeriod, "signal_period": period,
	}},
	"macd_slope": {[]string{"macd_slope", "macd_signal_slope", "macd_hist_slope"}, parameters{
		"series_type": dailySeries, "fast_period": boundedPeriod,
		"slow_period": boundedPeriod, "signal_period": period,
		"time_period": boundedPeriod,
	}},
	"macdext": {[]string{"macd", "macd_signal", "macd_hist"}, parameters{
		"series_type": dailySeries, "fast_period": boundedPeriod,
		"fast_ma_type": movingAverage, "slow_period": boundedPeriod,
		"slow_ma_type": movingAverage, "signal_period": period,
		"signal_ma_type": movingAverage,
	}},
	"mama": {[]string{"mama", "fama"}, parameters{
		"series_type": dailySeries, "fast_limit": numeric,
		"slow_limit": numeric,
	}},
	"max":              {[]string{"max"}, seriesPeriod},
	"maxindex":         {[]string{"maxidx"}, seriesPeriod},
	"mcginley_dynamic": {[]string{"mcginley_dynamic"}, periodOnly},
	"medprice":         {[]string{"medprice"}, nil},
	"mfi":              {[]string{"mfi"}, periodOnly},
	"midpoint":         {[]string{"midpoint"}, seriesPeriod},
	"midprice":         {[]string{"midprice"}, periodOnly},
	"min":              {[]string{"min"}, seriesPeriod},
	"minindex":         {[]string{"minidx"}, seriesPeriod},
	"minmax":           {[]string{"min", "max"}, seriesPeriod},
	"minmaxindex":      {[]string{"minidx", "maxidx"}, seriesPeriod},
	"minus_di":         {[]string{"minus_di"}, periodOnly},
	"minus_dm":         {[]string{"minus_dm"}, periodOnly},
	"mom":              {[]string{"mom"}, seriesPeriod},
	"mult":             {[]string{"mult"}, twoSeries},
	"natr":             {[]string{"natr"}, periodOnly},
	"obv":              {[]string{"obv"}, seriesOnly},
	"percent_b": {[]string{"percent_b"}, parameters{
		"series_type": dailySeries, "time_period": boundedPeriod,
		"sd": positiveNumber, "ma_type": movingAverage,
	}},
	"pivot_points_hl": {[]string{"pivot_point_h", "pivot_point_l"}, periodOnly},
	"plus_di":         {[]string{"plus_di"}, periodOnly},
	"plus_dm":         {[]string{"plus_dm"}, periodOnly},
	"ppo": {[]string{"ppo"}, parameters{
		"series_type": dailySeries, "fast_period": boundedPeriod,
		"slow_period": boundedPeriod, "ma_type": movingAverage,
	}},
	"roc":     {[]string{"roc"}, seriesPeriod},
	"rocp":    {[]string{"rocp"}, seriesPeriod},
	"rocr":    {[]string{"rocr"}, seriesPeriod},
	"rocr100": {[]string{"rocr100"}, seriesPeriod},
	"rsi":     {[]string{"rsi"}, seriesPeriod},
	"rvol":    {[]string{"rvol"}, periodOnly},
	"sar":     {[]string{"sar"}, parameters{"acceleration": numeric, "maximum": numeric}},
	"sarext": {[]string{"sarext"}, parameters{
		"start_value": numeric, "offset_on_reverse": numeric,
		"acceleration_limit_long": numeric, "acceleration_long": numeric,
		"acceleration_max_long": numeric, "acceleration_limit_short": numeric,
		"acceleration_short": numeric, "acceleration_max_short": numeric,
	}},
	"sma":  {[]string{"sma"}, seriesPeriod},
	"sqrt": {[]string{"sqrt"}, seriesOnly},
	"stddev": {[]string{"stddev"}, parameters{
		"series_type": dailySeries, "time_period": boundedPeriod,
		"sd": positiveNumber,
	}},
	"stoch": {[]string{"slow_k", "slow_d"}, parameters{
		"fast_k_period": boundedPeriod, "slow_k_period": boundedPeriod,
		"slow_d_period": boundedPeriod, "slow_kma_type": movingAverage,
		"slow_dma_type": movingAverage,
	}},
	"stochf": {[]string{"fast_k", "fast_d"}, parameters{
		"fast_k_period": boundedPeriod, "fast_d_period": boundedPeriod,
		"fast_dma_type": movingAverage,
	}},
	"stochrsi": {[]string{"k", "d"}, parameters{
		"series_type": priceSeries, "rsi_length": boundedPeriod,
		"stoch_length": boundedPeriod, "k_period": boundedPeriod,
		"slow_kma_type": movingAverage, "d_period": boundedPeriod,
		"slow_dma_type": movingAverage,
	}},
	"sub":                          {[]string{"sub"}, twoSeries},
	"sum":                          {[]string{"sum"}, seriesPeriod},
	"supertrend":                   {[]string{"supertrend"}, parameters{"period": boundedPeriod, "multiplier": integer}},
	"supertrend_heikinashicandles": {[]string{"supertrend", "heikinhighs", "heikinopens", "heikincloses", "heikinlows"}, parameters{"period": boundedPeriod, "multiplier": integer}},
	"t3ma": {[]string{"t3ma"}, parameters{
		"series_type": dailySeries, "time_period": boundedPeriod,
		"v_factor": unitFraction,
	}},
	"tema":     {[]string{"tema"}, parameters{"series_type": dailySeries, "time_period": period}},
	"trange":   {[]string{"trange"}, nil},
	"trima":    {[]string{"trima"}, seriesPeriod},
	"tsf":      {[]string{"tsf"}, seriesPeriod},
	"typprice": {[]string{"typprice"}, nil},
	"ultosc": {[]string{"ultosc"}, parameters{
		"time_period_1": boundedPeriod, "time_period_2": boundedPeriod,
		"time_period_3": boundedPeriod,
	}},
	"var":      {[]string{"var"}, seriesPeriod},
	"vwap":     {[]string{"vwap_lower", "vwap", "vwap_upper"}, parameters{"sd_time_period": period, "sd": positiveNumber}},
	"wclprice": {[]string{"wclprice"}, nil},
	"willr":    {[]string{"willr"}, periodOnly},
	"wma":      {[]string{"wma"}, seriesPeriod},
}
