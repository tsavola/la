;; Copyright (c) 2026 Timo Savola
;; SPDX-License-Identifier: BSD-3-Clause

(progn
  (defun report-to-stderr (c)
    (format *error-output* "~&Fatal error: ~a~%" c)
    (ignore-errors
      (sb-debug:print-backtrace :condition c :stream *error-output* :wait nil)))
  (setf *debugger-hook*
	(lambda (c hook)
	  (declare (ignore hook))
	  (report-to-stderr c)))
  (unwind-protect
       (handler-case
	   (eval (read))
	 (serious-condition (c)
	   (report-to-stderr c)))
    (finish-output *standard-output*)
    (finish-output *error-output*)
    (save-lisp-and-die ".la.core")))
