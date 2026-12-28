;; -*- lexical-binding: t -*-
;;
;; Copyright (c) 2026 Timo Savola
;; SPDX-License-Identifier: BSD-3-Clause

(require 'markdown-mode)

(define-derived-mode la-message-mode markdown-mode "La-Message"
  "Markdown editing with semicolon comments."
  (setq-local comment-start "; "
              comment-end ""
              comment-start-skip ";+[ \t]*"
              comment-add 0
              comment-use-syntax nil))

(add-to-list 'auto-mode-alist '("/la-message\\'" . la-message-mode))

(provide 'la-message-mode)
