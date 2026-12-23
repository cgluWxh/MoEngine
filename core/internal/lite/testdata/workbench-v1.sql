-- 虚构的最小节点库（user_version = 1）。用于检查转换脚本的目标形状。
-- 工作 …01 有两个对话、一份题库数据和一个 PDF；b.md 独立打开，不属于任何工作。
INSERT INTO metadata VALUES(1,'directory','"/example/work"');
INSERT INTO node_resources VALUES('res_quiz','file','/example/work/quiz.html','期末题库',1);
INSERT INTO node_resources VALUES('res_pdf','file','/example/work/report.pdf','',0);
INSERT INTO node_resources VALUES('res_note','file','/example/other/b.md','',0);
INSERT INTO workspaces VALUES('00000000-0000-4000-a000-000000000001','复习','/example/work',1000);
INSERT INTO workspace_sessions VALUES('00000000-0000-4000-a000-000000000001','00000000-0000-4000-a000-000000000001','general','/example/work','',1000);
INSERT INTO workspace_sessions VALUES('00000000-0000-4000-a000-000000000002','00000000-0000-4000-a000-000000000001','discussion','/example/work','',2000);
INSERT INTO workspace_resources VALUES('use-quiz','res_quiz','00000000-0000-4000-a000-000000000001','m-quiz','quiz-project','d-review','/example/work','quiz','Quiz');
INSERT INTO workspace_resources VALUES('use-pdf','res_pdf','00000000-0000-4000-a000-000000000001','doc-report','','','/example/work','report.pdf','report.pdf');
INSERT INTO workspace_resources VALUES('use-note','res_note',NULL,'doc-note','','','/example/other','b.md','b.md');
INSERT INTO presentation_intents VALUES(1,'show-1','use-quiz','00000000-0000-4000-a000-000000000001','',0,1100);
INSERT INTO presentation_intents VALUES(2,'show-2','use-pdf','00000000-0000-4000-a000-000000000002','',0,2100);
INSERT INTO presentation_intents VALUES(3,'show-3','use-note','','',0,3000);
INSERT INTO message_resources VALUES('00000000-0000-4000-a000-000000000002','cid-1','res_pdf','','{"name":"report.pdf"}');
