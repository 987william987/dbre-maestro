-- 審查結果的結構化內容（規則代碼與參數），前端依語系組成訊息；message 保留原文字。
ALTER TABLE ticket_review_results ADD COLUMN issues JSON NULL AFTER message;
