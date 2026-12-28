// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 alibaba/open-code-review Contributors

export const SIDEBAR_VIEW_ID = 'smort.sidebar';
export const COMMENT_CONTROLLER_ID = 'smort-review';

export const COMMANDS = {
  reviewStart: 'smort.review.start',
  reviewCancel: 'smort.review.cancel',
  configOpen: 'smort.config.open',
  commentApply: 'smort.comment.apply',
  commentDiscard: 'smort.comment.discard',
  commentFalsePositive: 'smort.comment.falsePositive',
  commentCopyAgentPrompt: 'smort.comment.copyAgentPrompt',
} as const;
