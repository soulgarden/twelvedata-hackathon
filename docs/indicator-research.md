# Twelve Data indicator research

[Guide](../README.md) · [Rule behavior](engine-semantics.md#selecting-an-indicator-line) · [Architecture](architecture.md#l4-and-l5-targets)

Use the [catalog comparison](#catalog-and-output-selection) to trace how the
engine chooses an output line. The [historical comparison](#reproducing-the-historical-comparison)
tests candidate formulas against provider data. See the [indicator cases](engine-test-matrix.md#indicators)
for test inputs and the [acceptance checklist](verification.md#acceptance-checklist)
for the evidence needed to claim support. The [verification status](../README.md#verification-status)
covers runs of the engine itself.

**12 December 2026 UTC · L1 and L4.** The daily catalog can cover 102 documented
indicators. Historical REST probes support the formulas below, with one near-zero
MACD histogram error above the [0.5% target][brief] in the baseline run.
These are observations and candidate models. Live incremental updates, correction
history depth and a production precision policy remain unverified.

## Catalog and output selection

The [OpenAPI document][spec], all 102 [indicator pages][index] and the 102 enabled
entries among 112 [metadata records][metadata] agreed on method names. We found
82 single-line and 20 multi-line methods, 136 method/line pairs and 213 occurrences
of 63 calculation parameter names, separate from 22 shared request controls.

To reproduce the catalog, select GET operations tagged `technical_indicator`.
Resolve schema references for JSON responses with status 200. Read
`values.items.properties`, exclude `datetime` and auxiliary OHLCV fields and
sort by numeric `x-order`. This matched the field lists and examples on all 102
pages. The observed `output_values` metadata keys were alphabetical. They differed
on 16 lists, including 14 first keys. For example, metadata put `lower_band` first.
The brief and endpoint both put `upper_band` first.

**Proposal.** Validate against a reviewed snapshot at rule creation. Omission
selects the first applicable declared line regardless of JSON key order. Accept
an explicit sole key, including `maxindex → maxidx` and `minindex → minidx`.
The brief requires `400` with a reason for unknown keys. A selected line can be
missing on a row, as with three optional [Ichimoku][ichimoku] lines. Resolve
`output` locally and forward only supplied daily calculation parameters.

### Defaults and exceptions

All six stream method pages and metadata give `series_type=close`. OpenAPI gives
`open` for these six. Its defaults disagree with endpoint pages on 63 occurrences
of `series_type` or `series_type_2`. Stream tests require price inputs only.
The REST schema also lists volume on 68 parameters whose metadata omits it.

| Method | Endpoint defaults apart from series | Output keys in order |
| --- | --- | --- |
| [sma](https://twelvedata.com/docs/llms/overlap-studies/sma.md) | time_period 9 | sma |
| [ema](https://twelvedata.com/docs/llms/overlap-studies/ema.md) | time_period 9 | ema |
| [rsi](https://twelvedata.com/docs/llms/momentum-indicators/rsi.md) | time_period 14 | rsi |
| [roc](https://twelvedata.com/docs/llms/momentum-indicators/roc.md) | time_period 9 | roc |
| [macd](https://twelvedata.com/docs/llms/momentum-indicators/macd.md) | fast_period 12, slow_period 26, signal_period 9 | macd, macd_signal, macd_hist |
| [bbands](https://twelvedata.com/docs/llms/overlap-studies/bbands.md) | time_period 20, sd 2, ma_type SMA | upper_band, middle_band, lower_band |

Check method-specific scalar types, enums and supported bounds. Of 127 numeric
parameters, 98 have bounds in prose and none have schema minimum or maximum
keywords. For the six methods above, pages give 1–800 for `time_period`,
`fast_period` and `slow_period` where present. Metadata gives `signal_period`
a minimum of 1. Its upper limit and any fast/slow ordering constraint remain open.

The demo checks used `/technical_indicators` plus ten GETs for AAPL with
`interval=1day&outputsize=1`. The daily values were for 2026-12-11.

- `/sma`, `/macd` and `/bbands` confirmed close, the defaults and the line order above.
- [VWAP][vwap] returned only `vwap` without band parameters. With
  `sd=2&sd_time_period=9` it returned `vwap_lower, vwap, vwap_upper`.
  This suggests resolving available lines by parameter set before choosing a default.
- [Stochastic RSI][stochrsi] returned `k, d` with `rsi_length=14`, `stoch_length=14`,
  `k_period=3` and `d_period=3`. Metadata listed `fast_d, fast_k` and different inputs.
- `/dpo`, `/percent_b` and `/willr` reported periods 21, 20 and 14.
  The page defaults were 9, 9 and 14. Metadata gave 21, 20 and 9.
- `/bbands?sd=0.5` succeeded and echoed 0.5. Prose gives a minimum of 1.
  Metadata lists 0.001–50. The two endpoints of that range remain untested.

## Reproducing the historical comparison

All 40 historical demo GETs returned HTTP 200 on 12 December at 12:34–12:36 UTC.
Query [earliest_timestamp][earliest] with `timezone=UTC` for each pair. The
first candles matched these starts. Query [time_series][timeseries] and
the six indicators over the same inclusive `start_date` and `end_date` using
`timezone=UTC&order=asc&outputsize=3500&dp=8&format=JSON`. For indicators add
`series_type=close&include_ohlc=true`. Set `time_period=14` for SMA, EMA, RSI
and ROC. Specify the MACD and BBANDS parameters in the defaults table explicitly.
Align by timestamp and check all four OHLC fields against the price series.

| Symbol | Interval | Start UTC | End UTC | Closed candles |
| --- | --- | --- | --- | ---: |
| AAPL | 1min | 2020-03-24 14:07 | 2020-03-27 14:07 | 1,161 |
| BTC/USD | 5min | 2020-03-25 04:20 | 2020-04-01 04:20 | 2,014 |
| EUR/USD | 1h | 2020-01-30 07:00 | 2020-04-29 07:00 | 1,561 |

All 4,736 candles matched on timestamps and OHLC. Six AAPL requests for 2020-03-24
15:22–15:31 UTC with `order=desc` reproduced all 100 line values from bars 76–85.
Short responses may reflect earlier history. In the organizer's `evals/public_candles.json`,
all 163 computable SMA(20) values passed. Starting RSI(14) cold missed 166 of 198.
Inferring gain and loss state from the first two RSI observations per symbol, then
applying Wilder's recurrence, matched all 282 remaining points within 0.5%.

### Candidate calculations

Process closes oldest first and count bars from 1. All lines were numeric from bar 1.
The API supplied 624 leading zeros and no readiness flag. Positions below record
**first nonzero** values. Padding is an inference. A ready value can be zero.

- SMA averages the last N closes. EMA starts with their mean at bar N and updates
  with weight `2/(N+1)`. Both first differed from zero at N.
- RSI starts at N+1 with mean gains and losses over N changes, then smooths
  both with Wilder's weight `1/N`. Using `2/(N+1)` missed 4,546 comparisons.
  Compute `100 × gain / (gain + loss)`. ROC starts at N+1 with
  `100 × (close / close_N_bars_ago − 1)`. Fully flat RSI initialization and a
  zero ROC denominator were absent from the sample.
- BBANDS first differed from zero at N. Use SMA plus or minus `sd` times the
  population standard deviation. Seeding EMA at the first close and using sample
  deviation also met 0.5%, with maximum absolute errors of 13.66 and 9.11
  respectively. The mean seed and population model each stayed below 2.35e−8.
- For MACD periods F, S, H, seed each EMA separately at its own period mean.
  From bar `S+H−2`, compute the line as fast EMA minus slow EMA. Starting
  from zero, update the signal with weight `2/(H+1)` on each new line value.
  The histogram equals line minus signal from bar `S+H−1`.
  The first nonzero line/signal and histogram bars were
  33/34 for 12/26/9, 8/9 for 3/7/3, 7/8 for 3/7/2, 10/11 for 3/7/5 and
  14/15 for 5/12/4. Other settings, including H=1, remain unverified.

The four additional MACD configurations used AAPL 1min on 2020-03-24 from
14:07 to 17:07 UTC, with 179 aligned bars. Other variants used SMA(2), EMA(3),
RSI(2 and 3), ROC(2) and BBANDS(2, SMA, 2). All 3,458 additional comparable
values met the target, with maximum relative error 0.00750%. Two identical
closes at 15:39 and 15:40 still produced BBANDS(2) offsets of ±0.00000191.

### Precision near zero

Across ten lines the main run compared 46,736 values after the initial prefixes.
All 11 zero references were ROC values with zero absolute error. For nonzero
references use `100 × abs(model − API) / abs(API)`. Both misses below occurred
on EUR/USD 1h `macd_hist`, one per calculation method.

| Calculation | UTC | Model | API | Error |
| --- | --- | ---: | ---: | ---: |
| Binary64, unrounded | 2020-02-26 23:00 | −1.85697972e−7 | −1.9e−7 | 2.2642% |
| Round final output to eight places | 2020-04-15 02:00 | 0.00000164 | 0.00000165 | 0.6061% |

Rounding fixed the first miss and introduced the second. Converting each input
close to binary32, calculating in binary64 and rounding only the final output to
eight decimal places brought all 46,736 within tolerance. Of those, 44,904 matched
exactly, including all 13,917 MACD outputs. This precision diagnostic cannot
establish provider internals or justify rounding live rule comparisons.

[Back to Verification](verification.md) · [Back to the guide](../README.md)

[brief]: https://github.com/twelvedata/hackathon-backend/blob/2e3823144cdefe625be24935c35fd06313dd95b6/README.md
[spec]: https://api.twelvedata.com/doc/swagger/openapi.json
[index]: https://twelvedata.com/docs/llms/technical-indicators.md
[metadata]: https://twelvedata.com/docs/llms/supporting-metadata/technical-indicators-interface.md
[ichimoku]: https://twelvedata.com/docs/llms/overlap-studies/ichimoku.md
[vwap]: https://twelvedata.com/docs/llms/overlap-studies/vwap.md
[stochrsi]: https://twelvedata.com/docs/llms/momentum-indicators/stochrsi.md
[earliest]: https://twelvedata.com/docs/llms/discovery/earliest-timestamp.md
[timeseries]: https://twelvedata.com/docs/llms/market-data.md
