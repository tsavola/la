# `la`

AI agent prototype. Based on Common Lisp evaluation which does all the work ("code mode"). Each agent invocation takes one prompt, processes it, and exits. The lisp state persists across invocations.

Session state is stored in current working directory: LLM context (message history) in file `.la.session` and lisp state in file `.la.core`.

The lisp evaluation is sandboxed with limited read-only access to operating system directories, and write access to the current working directory. Networking is disabled by default.

Requires Linux, Steel Bank Common Lisp (sbcl) and Bubblewrap (bwrap). Building requires Go. Uses OpenAI API library, but tested with llama.cpp server.


## Installation

```
go install import.name/la/cmd/la@latest
```

The `la` binary is installed to directory `$(go env GOBIN)`.


## Configuration

Example `~/.config/la/config.toml`:

```toml
[provider]
baseurl = "http://127.0.0.1:8080"

[model]
name = "unsloth/Qwen4-35B-A3B-GGUF:Q4_K_M"

[reasoning]
effort = "low"

[bubblewrap]
initscript = "~/.config/la/sandbox.sh"
options = ["--ro-bind", "/home/elite/stuff", "/home/elite/stuff"]

[glamour]
style = "dark"
```

If set, the `bubblewrap.initscript` file contents are evaluated inside the sandbox using `/bin/sh` just before each lisp evaluation.


## Usage example

Give the prompt on the command line (multiple arguments are concatenated):

```
$ la run quick stock market simulation

  I'll create a quick stock market simulation that models price movements,
  supply/demand dynamics, and tracks portfolio performance over multiple time
  steps.

(defparameter *market* (let ((stocks '(("ACME" 10 … alized with 4 stocks and $10,000 starting cash")
(defun random-walk-step (price volatility) "Simul … .3 change)))) (print "Helper functions defined")
(defun update-market-step (market) "Advance marke … tory))))) (print "Market step function defined")
(defun simple-trade-decision (market stock) "Simp … shares 1)))))))) (print "Trading logic defined")
(defun run-simulation (market steps) "Run the sim … et trades))) (print "Simulation runner defined")
(defun portfolio-value (market) "Calculate total  … IN" "LOSS"))))) (print "Analysis functions defined")
;; Run the simulation for 50 time steps (multiple … me) (getf trade :shares) (getf trade :price)))))

  The trading logic needs adjustment - the buy condition had a bug. Let me fix
  it and rerun:

;; Fix the trading logic - the buy condition was  …  dip")) (t nil)))) (print "Fixed trading logic")
;; Reset market and run again (defparameter *mark … tf t :name) (getf t :price) (getf t :action)))))

  I have a variable naming conflict with T. Let me fix that:

(multiple-value-bind (final-market trades) (run-s …  :action) (getf trd :name) (getf trd :price)))))

  The trends aren't triggering trades because the thresholds are too strict.
  Let me check what trend values we're actually getting:

;; Debug: check trend values over time (let ((m * …  trend = ~a~%" (getf s :name) (getf s :trend))))

  The trend is staying at 0 because update-trend isn't being called
  correctly. The issue is that the trend update happens inside update-market-
  step but it's using the new price vs old price. Let me trace the issue:

;; The problem: update-trend gets a temporary lis … (print "v2 functions defined - checking trends")
;; Let me rewrite the whole simulation cleanly in … n (getf *mkt* :log) do (format t " ~a~%" entry))

  The rounding is hiding the actual prices. Let me fix the display:

(format t "~%========== STOCK MARKET SIMULATION R … n (getf *mkt* :log) do (format t " ~a~%" entry))
;; Fix format strings - SBCL uses ~F not ~$,2F (d …  h)) (s (find name (getf *mkt* :prices) :key #'sim-stock-name :test #'string=)) (cur-p (if s (sim-stock-price s) 0)) (pnl (* 100.0 (/ (- cur-p buy-p) buy-p)))) (format t " ~a: bought @$~F → now $~F (~a% ~a)~%" name (round buy-p 100) (round cur-p 100) (round pnl 100) (if (> pnl 0) "PROFIT ✓" "LOSS ✗")))) (format t "~% Trade History (~a trades):~%" (length (getf *mkt* :log))) (loop for entry in (getf *mkt* :log) do (format t " ~a~%" entry))
(defun fmt$ (n) (format nil "$~,2F" n)) (format t … p) buy-p)))) (format t " ~a: $~F → $~F [~a~a%]~%" name (float buy-p 1 2) (float cur-p 1 2) (if (> pnl 0) "+" "") (float pnl 1 2)))) (format t "~n TRADE LOG (~a total):~n" (length (getf *mkt* :log))) (loop for entry in (getf *mkt* :log) do (format t " ~a~%" entry))
(defun fmt$ (n) (format nil "$~F" (float n 1 2))) … (format t " Step ~2a: ~a ~%" time (fmt$ val)))))
(defun fmt$ (n) (format nil "$~F" n)) (defun rnd2 … at t " Step ~2a: ~a~%" time (fmt$ (rnd2 val)))))
;; The trade log formatting has a bug - prices sh …  t "*")) (format t " ~a~%" (rnd2 (- v 10000)))))

  The simulation ran successfully. Here's a summary of what happened:

  ## Stock Market Simulation Results

  Setup:

  • 4 stocks: ACME ($100), GLOBEX ($250), INITECH ($75), UMBRELLA ($45)
  • Starting capital: $10,000
  • 50 time steps with momentum-based trading strategy

  Final Results:

   Metric                               │ Value
  ──────────────────────────────────────┼─────────────────────────────────────
   Final Portfolio                      │ $10,050.34
   Return                               │ +0.5%
   Total Trades                         │ 18

  Final Stock Prices:

  • ACME: $86.46 (momentum: -0.43%)
  • GLOBEX: $266.01 (momentum: +1.0%)
  • INITECH: $61.57 (momentum: -2.01%)
  • UMBRELLA: $78.57 (momentum: +1.71%)

  Open Positions:

  • GLOBEX: bought at $222.58 → now $266.01 (+19.51% profit)
  • UMBRELLA: bought at $73.87 → now $78.57 (+6.37% profit)

  Strategy Used: Momentum-based — buy when momentum is positive (>0.5%), sell
  when momentum turns negative (<-0.5%). The strategy caught GLOBEX's big run
  and made a small profit overall despite the random walk nature of the
  market. The portfolio value stayed relatively stable around $10,000 with
  minor fluctuations, which is realistic for a short 50-step simulation.

```

The prompt can also be read from stdin:

```
$ echo "summarize the custom functions and data your lisp state" | la
;; Gather all relevant definitions and state from … p for fn in fn-names do (format t " ~a~%" fn))))
;; Show the actual source of each function (loop  … -~%" fn) (format t "~a~%" (symbol-function fn)))
;; Use sb-introspect or just list what's availabl … s)) (mapcar #'sim-stock-name (getf m :prices))))
(format t "~%=== GLOBAL VARIABLES ===~%") (dolist … ~%" (mapcar #'sim-stock-name (getf m :prices))))
(let () (format t "~%=== GLOBAL VARIABLES ===~%") … %" (mapcar #'sim-stock-name (getf m :prices)))))
(format t "~%=== FUNCTION SIGNATURES & PURPOSES = … T* - ACTIVE final simulation state (time=50)~%")

  Here's a summary of everything in my current Lisp state:

  --------

  ## Custom Functions

   # │ Function                         │ Purpose
  ───┼──────────────────────────────────┼─────────────────────────────────────
   1 │ (rand-gauss)                     │ Box-Muller transform — generates
     │                                  │ standard normal random variable
   2 │ (step-price price vol            │ One price tick: geometric random
     │ momentum)                        │ walk with momentum drift. Formula:
     │                                  │ price * exp(momentum*0.3 +
     │                                  │ shock*0.7*vol)
   3 │ (make-market)                    │ Creates initial market plist with 4
     │                                  │ stocks and $10,000 cash
   4 │ (port-val market)                │ Total portfolio value = cash +
     │                                  │ holdings valued at current prices
   5 │ (run-market plist steps)         │ Main simulation loop — updates
     │                                  │ prices, momentum, executes trades,
     │                                  │ records snapshots
   6 │ (fmt$ n)                         │ Formats number as dollar string
     │                                  │ (e.g. "$86.46")
   7 │ (rnd2 n)                         │ Rounds to 2 decimal places

  ## Defstructs

   Struct                  │ Slots
  ─────────────────────────┼──────────────────────────────────────────────────
   sim-stock               │ name, price, vol, momentum, last-price
   sim-holding             │ name, buy-price, buy-time

  ## Global Variables

   Variable         │ Type │ Description
  ──────────────────┼──────┼──────────────────────────────────────────────────
   *MARKET*         │ CONS │ Initial market plist (stale, from early
                    │      │ attempts)
   *FINAL-MARKET*   │ CONS │ Result from first run attempt (stale)
   *TRADES*         │ NULL │ Unused
   *FINAL*          │ CONS │ Result from second run (stale)
   *TRADE-LOG*      │ NULL │ Unused
   *MKT*            │ CONS │ Active final simulation state (time=50, 2
                    │      │ holdings, 18 trades, 50 snapshots)

  ## Trading Logic (inside run-market)

  • Buy signal: momentum > +0.5% and no existing position and enough cash
  • Sell signal: momentum < −0.5% and position exists
  • Momentum update: exponential moving average of returns (0.75 *
  old_momentum + 0.25 * price_change)
  • Price model: geometric Brownian motion with momentum-as-drift

```

If writing the prompt interactively to stdin, terminate it with Ctrl-D.
