import sqlite3


def observe(db, folder, item, removed=False):
    with db:
        if removed:
            db.execute("DELETE FROM folder_presence WHERE folder=? AND item=?", (folder, item))
        else:
            db.execute("INSERT OR IGNORE INTO item VALUES (?)", (item,))
            db.execute("INSERT OR IGNORE INTO folder_presence VALUES (?,?)", (folder, item))


for order in ([("A", True), ("B", False)], [("B", False), ("A", True)]):
    db = sqlite3.connect(":memory:")
    db.executescript("""
        PRAGMA foreign_keys=ON;
        CREATE TABLE item (id TEXT PRIMARY KEY COLLATE BINARY);
        CREATE TABLE folder_presence (folder TEXT, item TEXT REFERENCES item(id), PRIMARY KEY (folder,item));
        CREATE TABLE case_link (caseid TEXT, item TEXT REFERENCES item(id), PRIMARY KEY (caseid,item));
    """)
    observe(db, "A", "xY")
    observe(db, "A", "xy")
    db.execute("INSERT INTO case_link VALUES ('case', 'xY')")
    db.commit()
    for folder, removed in order:
        observe(db, folder, "xY", removed)
        assert db.execute("SELECT item FROM case_link").fetchall() == [("xY",)]
    assert db.execute("SELECT folder,item FROM folder_presence ORDER BY folder").fetchall() == [("A","xy"),("B","xY")]
    print(order, '-> A/xy, B/xY; case link preserved at every step')
