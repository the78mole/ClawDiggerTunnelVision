-- Written by the last version in Python, with every kind of entry that is taken over.
PRAGMA user_version = 15;
BEGIN TRANSACTION;
CREATE TABLE actions (
    number INTEGER PRIMARY KEY,
    id TEXT NOT NULL UNIQUE,
    token TEXT NOT NULL,
    way TEXT NOT NULL,
    at REAL NOT NULL,
    state TEXT NOT NULL DEFAULT 'running',
    answer TEXT NOT NULL DEFAULT '',
    job INTEGER
) STRICT;
CREATE TABLE answers (
    job INTEGER NOT NULL REFERENCES jobs (id),
    part INTEGER NOT NULL DEFAULT 0,
    step INTEGER NOT NULL,
    data TEXT NOT NULL,
    usage TEXT NOT NULL,
    PRIMARY KEY (job, part, step)
) STRICT;
CREATE TABLE cancelled_batches (id TEXT PRIMARY KEY, job INTEGER NOT NULL REFERENCES jobs (id)) STRICT;
CREATE TABLE checks (job INTEGER PRIMARY KEY REFERENCES jobs (id), run INTEGER NOT NULL, shown TEXT NOT NULL) STRICT;
INSERT INTO "checks" VALUES(4,9,'{"status": "completed"}');
CREATE TABLE commands (comment INTEGER PRIMARY KEY, repository TEXT NOT NULL, at REAL NOT NULL, command TEXT NOT NULL DEFAULT '', author TEXT NOT NULL DEFAULT '') STRICT;
INSERT INTO "commands" VALUES(77,'a/b',1800000004.0,'review deep','mole');
CREATE TABLE conversations (
    job INTEGER NOT NULL REFERENCES jobs (id),
    part INTEGER NOT NULL DEFAULT 0,
    data TEXT NOT NULL,
    PRIMARY KEY (job, part)
) STRICT;
CREATE TABLE jobs (
    id INTEGER PRIMARY KEY,
    repository TEXT NOT NULL,
    number INTEGER NOT NULL,
    head TEXT NOT NULL,
    target TEXT NOT NULL,
    title TEXT NOT NULL,
    description TEXT NOT NULL,
    requested INTEGER NOT NULL DEFAULT 0,
    force INTEGER NOT NULL DEFAULT 0,
    state TEXT NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    created REAL NOT NULL,
    ready_at REAL NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    model TEXT NOT NULL DEFAULT ''
, author_group TEXT NOT NULL DEFAULT '', marker TEXT NOT NULL DEFAULT '', estimate REAL NOT NULL DEFAULT 0, batch_since REAL, deep INTEGER NOT NULL DEFAULT 0, comment INTEGER, base TEXT NOT NULL DEFAULT '', unread TEXT, token TEXT NOT NULL DEFAULT '') STRICT;
INSERT INTO "jobs" VALUES(1,'a/b',1,'h1','base','Title ä','Body',0,0,'before','',1800000001.0,1800000001.0,0,'','','',0.0,NULL,0,NULL,'',NULL,'');
INSERT INTO "jobs" VALUES(2,'a/b',2,'h2','base','Title ä','Body',0,0,'waiting','',1800000002.0,1800000002.0,0,'','','',0.0,NULL,0,NULL,'',NULL,'');
INSERT INTO "jobs" VALUES(3,'x/gone',3,'h3','base','Title ä','Body',0,0,'done','',1800000003.0,1800000003.0,0,'m','','',0.0,NULL,0,NULL,'',NULL,'');
INSERT INTO "jobs" VALUES(4,'a/b',4,'h4','base','Title ä','Body',1,0,'done','',1800000004.0,1800000004.0,0,'m','maintainers','',0.0,NULL,1,77,'',NULL,'0123456789abcdef');
INSERT INTO "jobs" VALUES(5,'a/b',0,'h5','base','Title ä','Body',1,0,'running','',1800000000.0,1800000000.0,0,'','','',0.0,NULL,0,NULL,'',NULL,'');
INSERT INTO "jobs" VALUES(6,'a/b',0,'h6','base','Title ä','Body',1,0,'done','',1800000000.0,1800000000.0,0,'m','','',0.0,NULL,0,NULL,'',NULL,'');
INSERT INTO "jobs" VALUES(7,'a/b',7,'h7','base','Title ä','Body',0,0,'skipped','because',1800000007.0,1800000007.0,0,'','','',0.0,NULL,0,NULL,'',NULL,'');
CREATE TABLE notes (
    id INTEGER PRIMARY KEY,
    repository TEXT NOT NULL,
    number INTEGER NOT NULL,
    text TEXT NOT NULL,
    ready_at REAL NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0
) STRICT;
INSERT INTO "notes" VALUES(1,'a/b',2,'note',1800000005.0,0);
CREATE TABLE parts (
    job INTEGER NOT NULL REFERENCES jobs (id),
    number INTEGER NOT NULL,
    lines INTEGER NOT NULL,
    files TEXT NOT NULL,
    skipped INTEGER NOT NULL DEFAULT 0,
    data TEXT, begun INTEGER NOT NULL DEFAULT 0, ready_at REAL NOT NULL DEFAULT 0, attempts INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (job, number)
) STRICT;
INSERT INTO "parts" VALUES(5,1,5,'["a"]',0,NULL,0,0.0,0);
INSERT INTO "parts" VALUES(6,1,5,'["a"]',0,'{"verdict": "open", "findings": [{"kind": "defect", "rule": "SEC-01", "severity": "high", "path": "a.py", "line": 7, "title": "T", "text": "x"}], "fixed": [], "dropped": [], "reports": []}',1,0.0,0);
INSERT INTO "parts" VALUES(6,2,5,'["b"]',1,NULL,0,0.0,0);
CREATE TABLE posts (
    job INTEGER PRIMARY KEY REFERENCES jobs (id),
    state TEXT NOT NULL DEFAULT 'waiting',
    reason TEXT NOT NULL DEFAULT '',
    ready_at REAL NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0,
    guide TEXT
, verdict TEXT NOT NULL DEFAULT '', pending INTEGER NOT NULL DEFAULT 0, comment INTEGER, conversations TEXT NOT NULL DEFAULT '') STRICT;
INSERT INTO "posts" VALUES(4,'done','',1800000060.0,1,'{"summary":"s"}','open',1,77,'{"5": true}');
INSERT INTO "posts" VALUES(6,'waiting','',1800000061.0,0,NULL,'',0,NULL,'');
CREATE TABLE progress (job INTEGER PRIMARY KEY REFERENCES jobs (id), data TEXT NOT NULL) STRICT;
CREATE TABLE repositories (name TEXT PRIMARY KEY, first_seen REAL NOT NULL, comments_until TEXT NOT NULL DEFAULT '') STRICT;
INSERT INTO "repositories" VALUES('a/b',1791000000.0,'2027-01-15T08:00:00Z');
INSERT INTO "repositories" VALUES('x/gone',1800000000.0,'');
CREATE TABLE reviews (
    job INTEGER PRIMARY KEY REFERENCES jobs (id),
    at REAL NOT NULL,
    model TEXT NOT NULL,
    lines INTEGER NOT NULL,
    dollars REAL NOT NULL,
    data TEXT NOT NULL,
    text TEXT NOT NULL
) STRICT;
INSERT INTO "reviews" VALUES(3,1800000050.0,'m',12,1.25,'{"verdict": "open", "findings": [{"kind": "defect", "rule": "SEC-01", "severity": "high", "path": "a.py", "line": 7, "title": "T", "text": "x"}], "fixed": [], "dropped": [], "reports": []}','text ä');
INSERT INTO "reviews" VALUES(4,1800000050.0,'m',12,1.25,'{"verdict": "open", "findings": [{"kind": "defect", "rule": "SEC-01", "severity": "high", "path": "a.py", "line": 7, "title": "T", "text": "x"}], "fixed": [], "dropped": [], "reports": []}','text ä');
INSERT INTO "reviews" VALUES(6,1800000050.0,'m',12,1.25,'{"verdict": "open", "findings": [{"kind": "defect", "rule": "SEC-01", "severity": "high", "path": "a.py", "line": 7, "title": "T", "text": "x"}], "fixed": [], "dropped": [], "reports": []}','text ä');
CREATE TABLE signs_of_life (name TEXT PRIMARY KEY, at REAL NOT NULL) STRICT;
CREATE TABLE spending (
    at REAL NOT NULL,
    job INTEGER NOT NULL REFERENCES jobs (id),
    model TEXT NOT NULL,
    input INTEGER NOT NULL,
    output INTEGER NOT NULL,
    cache_write INTEGER NOT NULL,
    cache_read INTEGER NOT NULL,
    dollars REAL NOT NULL
, comment INTEGER, token TEXT NOT NULL DEFAULT '') STRICT;
INSERT INTO "spending" VALUES(1799308800.0,4,'m',1,2,10,100,3.0,NULL,'0123456789abcdef');
INSERT INTO "spending" VALUES(1800000000.0,4,'m',1,2,10,100,0.1,NULL,'0123456789abcdef');
INSERT INTO "spending" VALUES(1800003600.0,4,'m',1,2,10,100,1.0000004,NULL,'0123456789abcdef');
INSERT INTO "spending" VALUES(1800018000.0,6,'m',1,2,10,100,0.5,NULL,'0123456789abcdef');
INSERT INTO "spending" VALUES(1800018001.0,3,'m',1,2,10,100,40.0,NULL,'0123456789abcdef');
CREATE TABLE texts (
    language TEXT NOT NULL,
    text TEXT NOT NULL,
    translation TEXT NOT NULL,
    PRIMARY KEY (language, text)
) STRICT;
CREATE TABLE told (
    repository TEXT NOT NULL,
    number INTEGER NOT NULL,
    kind TEXT NOT NULL,
    PRIMARY KEY (repository, number, kind)
) STRICT;
CREATE TABLE whole_reviews (
    job INTEGER PRIMARY KEY REFERENCES jobs (id),
    left_out TEXT NOT NULL,
    issue INTEGER NOT NULL DEFAULT 0,
    advisory TEXT NOT NULL DEFAULT '',
    refused TEXT NOT NULL DEFAULT '',
    mark TEXT NOT NULL,
    ended TEXT NOT NULL DEFAULT ''
, batch INTEGER NOT NULL DEFAULT 0, finish_by REAL, continues INTEGER REFERENCES jobs (id)) STRICT;
INSERT INTO "whole_reviews" VALUES(5,'[]',0,'','','m1','',0,NULL,NULL);
INSERT INTO "whole_reviews" VALUES(6,'["big"]',6,'https://x','','m2','limit',1,NULL,NULL);
CREATE UNIQUE INDEX one_job_per_commit ON jobs (repository, number, head) WHERE requested = 0;
CREATE INDEX waiting_jobs ON jobs (state, ready_at);
CREATE INDEX spending_by_time ON spending (at);
COMMIT;
