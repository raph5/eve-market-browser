package main

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"maps"
	"slices"
	"time"

	_ "github.com/mattn/go-sqlite3"
	emd "github.com/raph5/eve-market-dump"
)

type dbTickMetric struct {
	Time       uint64
	Average    float64
	Volume     uint64
	IsBuyOrder bool
}

type dbDayMetric struct {
	Date       uint64
	Average    float64
	Highest    float64
	Lowest     float64
	OrderCount uint64
	Volume     uint64
}

func dbInit(dbPath string) (*sql.DB, *sql.DB, error) {
	dbWrite, err := sql.Open("sqlite3", dbPath+"?_busy_timeout=5000&_journal_mode=WAL&_synchronous=NORMAL&_txlock=immediate")
	if err != nil {
		return nil, nil, err
	}
	dbWrite.SetMaxOpenConns(1)

	dbRead, err := sql.Open("sqlite3", dbPath+"?_busy_timeout=5000&_journal_mode=WAL&_synchronous=NORMAL")
	if err != nil {
		return nil, nil, err
	}
	dbRead.SetMaxOpenConns(4)

	createTablesAndIndexs := `
  CREATE TABLE IF NOT EXISTS "Order" (
    Id INTEGER,  -- Not guaranteed to be unique
    RegionId INTEGER,
    Duration INTEGER,
    IsBuyOrder INTEGER,
    Issued INTEGER,
    LocationId INTEGER,
    MinVolume INTEGER,
    Price REAL,
    Range INTEGER,
    SystemId INTEGER,
    TypeId INTEGER,
    VolumeRemain INTEGER,
    VolumeTotal INTEGER
  );
  -- OrderTypeRegionIndex also serves "WHERE TypeId = ?" queries
  CREATE INDEX IF NOT EXISTS OrderTypeRegionIndex ON "Order" (TypeId, RegionId);

  -- The metric tables are WITHOUT ROWID so that rows are stored in primary key
  -- order: the history of a market is contiguous on disk and can be read in a
  -- few pages instead of one page per row. This matters because the DB is far
  -- larger than the RAM available for the page cache. The table is its own
  -- index, so no secondary index is needed.
  CREATE TABLE IF NOT EXISTS DayMetric (
    TypeId INTEGER,
    RegionId INTEGER,
    Date INTEGER,  -- Epoch Seconds
    OrderCount INTEGER,
    Volume INTEGER,
    Average REAL,
    Highest REAL,
    Lowest REAL,
    PRIMARY KEY (TypeId, RegionId, Date)
  ) WITHOUT ROWID;

  -- Time comes before LocationId so that "TypeId = ? AND Time >= ?" is a
  -- single range scan
  CREATE TABLE IF NOT EXISTS TickMetric (
    TypeId INTEGER,
    Time INTEGER,  -- Epoch Seconds
    LocationId INTEGER,
    Average REAL,
    Volume INTEGER,
    IsBuyOrder INTEGER,
    PRIMARY KEY (TypeId, Time, LocationId, IsBuyOrder)
  ) WITHOUT ROWID;

  CREATE TABLE IF NOT EXISTS Location (
    Id INTEGER PRIMARY KEY,
    TypeId INTEGER,
    OwnerId INTEGER,
    SystemId INTEGER,
    RegionId INTEGER,
    Name TEXT,
    Security REAL
  );
  CREATE INDEX IF NOT EXISTS LocationRegionIndex ON Location (RegionId);

  CREATE TABLE IF NOT EXISTS ActiveMarket (
    TypeId INTEGER,
    RegionId INTEGER,
    LastActivity INTEGER,  -- Epoch Seconds
    PRIMARY KEY (TypeId, RegionId)
  );

  CREATE TABLE IF NOT EXISTS TimeRecord (
    Key TEXT PRIMARY KEY,
    Time INTEGER  -- Epoch Seconds
  );`
	_, err = dbWrite.Exec(createTablesAndIndexs)
	if err != nil {
		return nil, nil, err
	}

	return dbWrite, dbRead, nil
}

func dbGetActiveMarkets(ctx context.Context) ([]emd.HistoryMarket, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	activeMarkets := make([]emd.HistoryMarket, 0, 100_000)

	rows, err := dbRead.QueryContext(timeoutCtx, "SELECT TypeId, RegionId FROM ActiveMarket")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var market emd.HistoryMarket
		err := rows.Scan(&market.TypeId, &market.RegionId)
		if err != nil {
			return nil, err
		}
		activeMarkets = append(activeMarkets, market)
	}

	err = rows.Err()
	if err != nil {
		return nil, err
	}
	return activeMarkets, nil
}

func dbGetKnownLocationMap(ctx context.Context) (map[uint64]struct{}, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	locationMap := make(map[uint64]struct{})

	rows, err := dbRead.QueryContext(timeoutCtx, "SELECT Id FROM Location")
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var id uint64
		err = rows.Scan(&id)
		if err != nil {
			return nil, err
		}
		locationMap[id] = struct{}{}
	}

	err = rows.Err()
	if err != nil {
		return nil, err
	}
	return locationMap, nil
}

func dbGetLocationMapForIds(ctx context.Context, locationId []uint64) (map[uint64]emd.Location, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	locationMap := make(map[uint64]emd.Location)

	stmt, err := dbRead.PrepareContext(timeoutCtx, "SELECT * FROM Location WHERE Id = ?")
	if err != nil {
		return nil, err
	}
	defer stmt.Close()

	for _, id := range locationId {
		var l emd.Location
		err = stmt.QueryRowContext(timeoutCtx, id).Scan(&l.Id, &l.TypeId, &l.OwnerId, &l.SystemId, &l.RegionId, &l.Name, &l.Security)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		locationMap[id] = l
	}
	return locationMap, nil
}

func dbGetDayMetricsForTypeAndRegion(ctx context.Context, typeId uint64, regionId uint64) ([]dbDayMetric, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	dayMetric := make([]dbDayMetric, 0, 512)

	query := `SELECT Date, OrderCount, Volume, Average, Highest, Lowest FROM DayMetric
WHERE TypeId = ? AND RegionId = ?
ORDER BY Date`
	rows, err := dbRead.QueryContext(timeoutCtx, query, typeId, regionId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var day dbDayMetric
		err := rows.Scan(&day.Date, &day.OrderCount, &day.Volume, &day.Average, &day.Highest, &day.Lowest)
		if err != nil {
			return nil, err
		}
		dayMetric = append(dayMetric, day)
	}

	err = rows.Err()
	if err != nil {
		return nil, err
	}
	return dayMetric, nil
}

func dbGetDayMetricsForTypeStartingFromDate(ctx context.Context, typeId uint64, date time.Time) ([]dbDayMetric, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	dayMetric := make([]dbDayMetric, 0, 512)

	query := `SELECT Date, OrderCount, Volume, Average, Highest, Lowest FROM DayMetric
WHERE TypeId = ? AND Date >= ?
ORDER BY Date`
	rows, err := dbRead.QueryContext(timeoutCtx, query, typeId, date.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var day dbDayMetric
		err := rows.Scan(&day.Date, &day.OrderCount, &day.Volume, &day.Average, &day.Highest, &day.Lowest)
		if err != nil {
			return nil, err
		}
		dayMetric = append(dayMetric, day)
	}

	err = rows.Err()
	if err != nil {
		return nil, err
	}
	return dayMetric, nil
}

func dbGetDayMetricsForTypeAndRegionStartingFromDate(ctx context.Context, typeId uint64, regionId uint64, date time.Time) ([]dbDayMetric, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	dayMetric := make([]dbDayMetric, 0, 512)

	query := `SELECT Date, OrderCount, Volume, Average, Highest, Lowest FROM DayMetric
WHERE TypeId = ? AND RegionId = ? AND Date >= ?
ORDER BY Date`
	rows, err := dbRead.QueryContext(timeoutCtx, query, typeId, regionId, date.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var day dbDayMetric
		err := rows.Scan(&day.Date, &day.OrderCount, &day.Volume, &day.Average, &day.Highest, &day.Lowest)
		if err != nil {
			return nil, err
		}
		dayMetric = append(dayMetric, day)
	}

	err = rows.Err()
	if err != nil {
		return nil, err
	}
	return dayMetric, nil
}

func dbGetDayMetricsLastDate(ctx context.Context) (time.Time, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	// The last date is kept in TimeRecord by dbAddDayMetrics, because
	// max(Date) has to scan the whole DayMetric table (Date is the last column
	// of the primary key). The scan is only a fallback for databases created
	// before the record existed.
	var dateUnix int64
	err := dbRead.QueryRowContext(timeoutCtx, "SELECT Time FROM TimeRecord WHERE Key = ?", dayMetricLastDateKey).Scan(&dateUnix)
	if errors.Is(err, sql.ErrNoRows) {
		err = dbRead.QueryRowContext(timeoutCtx, "SELECT max(Date) FROM DayMetric").Scan(&dateUnix)
	}
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(dateUnix, 0), nil
}

const dayMetricLastDateKey = "DayMetricLastDate"

func dbGetOrdersForType(ctx context.Context, typeId uint64) ([]emd.Order, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	orders := make([]emd.Order, 0, 512)

	rows, err := dbRead.QueryContext(timeoutCtx, `SELECT * FROM "Order" WHERE TypeId = ?`, typeId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var o emd.Order
		err = rows.Scan(
			&o.OrderId,
			&o.RegionId,
			&o.Duration,
			&o.IsBuyOrder,
			&o.Issued,
			&o.LocationId,
			&o.MinVolume,
			&o.Price,
			&o.Range,
			&o.SystemId,
			&o.TypeId,
			&o.VolumeRemain,
			&o.VolumeTotal,
		)
		if err != nil {
			return nil, err
		}
		orders = append(orders, o)
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}
	return orders, nil
}

func dbGetTickMetricsForTypeStartingFromDate(ctx context.Context, typeId uint64, date time.Time) ([]dbTickMetric, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	tickMetric := make([]dbTickMetric, 0, 512)

	query := `SELECT Time, Average, Volume, IsBuyOrder FROM TickMetric
WHERE TypeId = ? AND Time >= ?
ORDER BY Time`
	rows, err := dbRead.QueryContext(timeoutCtx, query, typeId, date.Unix())
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var tick dbTickMetric
		err := rows.Scan(&tick.Time, &tick.Average, &tick.Volume, &tick.IsBuyOrder)
		if err != nil {
			return nil, err
		}
		tickMetric = append(tickMetric, tick)
	}

	err = rows.Err()
	if err != nil {
		return nil, err
	}
	return tickMetric, nil
}

func dbGetTickMetricsForTypeAndRegionStartingFromDate(ctx context.Context, typeId uint64, regionId uint64, date time.Time) ([]dbTickMetric, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	tickMetric := make([]dbTickMetric, 0, 512)

	query := `SELECT Time, Average, Volume, IsBuyOrder FROM TickMetric
WHERE TypeId = ? AND Time >= ? AND (
	LocationId IN (
		SELECT Id FROM Location WHERE RegionId = ?
	)
	OR
	LocationId IN (
		` + getSqlNpcStationIdListForRegion(regionId) + `
	)
)
ORDER BY Time`
	rows, err := dbRead.QueryContext(timeoutCtx, query, typeId, date.Unix(), regionId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var tick dbTickMetric
		err := rows.Scan(&tick.Time, &tick.Average, &tick.Volume, &tick.IsBuyOrder)
		if err != nil {
			return nil, err
		}
		tickMetric = append(tickMetric, tick)
	}

	err = rows.Err()
	if err != nil {
		return nil, err
	}
	return tickMetric, nil
}

func dbGetTickMetricsForType(ctx context.Context, typeId uint64) ([]dbTickMetric, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	tickMetric := make([]dbTickMetric, 0, 512)

	query := `SELECT Time, Average, Volume, IsBuyOrder FROM TickMetric
WHERE TypeId = ?
ORDER BY Time`
	rows, err := dbRead.QueryContext(timeoutCtx, query, typeId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var tick dbTickMetric
		err := rows.Scan(&tick.Time, &tick.Average, &tick.Volume, &tick.IsBuyOrder)
		if err != nil {
			return nil, err
		}
		tickMetric = append(tickMetric, tick)
	}

	err = rows.Err()
	if err != nil {
		return nil, err
	}
	return tickMetric, nil
}

func dbGetTickMetricsForTypeAndRegion(ctx context.Context, typeId uint64, regionId uint64) ([]dbTickMetric, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	tickMetric := make([]dbTickMetric, 0, 512)

	query := `SELECT Time, Average, Volume, IsBuyOrder FROM TickMetric
WHERE TypeId = ? AND (
	LocationId IN (
		SELECT Id FROM Location WHERE RegionId = ?
	)
	OR
	LocationId IN (
		` + getSqlNpcStationIdListForRegion(regionId) + `
	)
)
ORDER BY Time`
	rows, err := dbRead.QueryContext(timeoutCtx, query, typeId, regionId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var tick dbTickMetric
		err := rows.Scan(&tick.Time, &tick.Average, &tick.Volume, &tick.IsBuyOrder)
		if err != nil {
			return nil, err
		}
		tickMetric = append(tickMetric, tick)
	}

	err = rows.Err()
	if err != nil {
		return nil, err
	}
	return tickMetric, nil
}

func dbGetOrdersForTypeAndRegion(ctx context.Context, typeId uint64, regionId uint64) ([]emd.Order, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	orders := make([]emd.Order, 0, 512)

	rows, err := dbRead.QueryContext(timeoutCtx, `SELECT * FROM "Order" WHERE TypeId = ? AND RegionId = ?`, typeId, regionId)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var o emd.Order
		err = rows.Scan(
			&o.OrderId,
			&o.RegionId,
			&o.Duration,
			&o.IsBuyOrder,
			&o.Issued,
			&o.LocationId,
			&o.MinVolume,
			&o.Price,
			&o.Range,
			&o.SystemId,
			&o.TypeId,
			&o.VolumeRemain,
			&o.VolumeTotal,
		)
		if err != nil {
			return nil, err
		}
		orders = append(orders, o)
	}

	if err = rows.Err(); err != nil {
		return nil, err
	}
	return orders, nil
}

func dbIsDayMetricTableEmpty(ctx context.Context) (bool, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	// count(*) would scan the whole table
	var isEmpty bool
	err := dbRead.QueryRowContext(timeoutCtx, "SELECT NOT EXISTS (SELECT 1 FROM DayMetric)").Scan(&isEmpty)
	if err != nil {
		return false, err
	}
	return isEmpty, nil
}

func dbAddDayMetrics(ctx context.Context, date time.Time, dayMetrics []emd.HistoryDay) error {
	dbWrite := ctx.Value("dbWrite").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	tx, err := dbWrite.BeginTx(timeoutCtx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	dateUnix := date.Unix()
	// OR REPLACE: the history worker may fetch the same date twice. A plain
	// INSERT would fail on the primary key and the worker would retry forever.
	stmt, err := tx.PrepareContext(timeoutCtx, "INSERT OR REPLACE INTO DayMetric VALUES (?,?,?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()

	// Inserting in primary key order walks the b-tree once from left to right
	// instead of jumping to a random leaf page for every row
	slices.SortFunc(dayMetrics, func(a, b emd.HistoryDay) int {
		return cmp.Or(cmp.Compare(a.TypeId, b.TypeId), cmp.Compare(a.RegionId, b.RegionId))
	})
	for _, d := range dayMetrics {
		_, err := stmt.ExecContext(timeoutCtx, d.TypeId, d.RegionId, dateUnix, d.OrderCount, d.Volume, d.Average, d.Highest, d.Lowest)
		if err != nil {
			return err
		}
	}

	// Read by dbGetDayMetricsLastDate. Written in the same transaction so it
	// can't disagree with the table. max() because dates may not be added in
	// order.
	_, err = tx.ExecContext(timeoutCtx, `INSERT INTO TimeRecord VALUES (?,?)
ON CONFLICT (Key) DO UPDATE SET Time = max(Time, excluded.Time)`, dayMetricLastDateKey, dateUnix)
	if err != nil {
		return err
	}

	err = tx.Commit()
	if err != nil {
		return err
	}
	return nil
}

func dbAddTickMetricMap(ctx context.Context, _time time.Time, tickMetricMap map[market]metric) error {
	dbWrite := ctx.Value("dbWrite").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	tx, err := dbWrite.BeginTx(timeoutCtx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	timeUnix := _time.Unix()
	stmt, err := tx.PrepareContext(timeoutCtx, "INSERT OR REPLACE INTO TickMetric VALUES (?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()

	// Inserting in primary key order walks the b-tree once from left to right
	// instead of jumping to a random leaf page for every row
	markets := slices.SortedFunc(maps.Keys(tickMetricMap), func(a, b market) int {
		return cmp.Or(
			cmp.Compare(a.typeId, b.typeId),
			cmp.Compare(a.locationId, b.locationId),
			compareBool(a.isBuyOrder, b.isBuyOrder),
		)
	})
	for _, m := range markets {
		_, err := stmt.ExecContext(timeoutCtx, m.typeId, timeUnix, m.locationId, tickMetricMap[m].average, tickMetricMap[m].volume, m.isBuyOrder)
		if err != nil {
			return err
		}
	}

	err = tx.Commit()
	if err != nil {
		return err
	}
	return nil
}

func dbAddLocations(ctx context.Context, newLocations []emd.Location) error {
	dbWrite := ctx.Value("dbWrite").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	tx, err := dbWrite.BeginTx(timeoutCtx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(timeoutCtx, "INSERT INTO Location VALUES (?,?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, l := range newLocations {
		_, err := stmt.ExecContext(timeoutCtx, l.Id, l.TypeId, l.OwnerId, l.SystemId, l.RegionId, l.Name, l.Security)
		if err != nil {
			return err
		}
	}

	err = tx.Commit()
	if err != nil {
		return err
	}
	return nil
}

func dbSetActiveMarkets(ctx context.Context, markets []emd.HistoryMarket, now time.Time) error {
	dbWrite := ctx.Value("dbWrite").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	tx, err := dbWrite.BeginTx(timeoutCtx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	stmt, err := tx.PrepareContext(timeoutCtx, "INSERT OR REPLACE INTO ActiveMarket VALUES (?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()

	nowUnix := now.Unix()
	for _, m := range markets {
		_, err := stmt.ExecContext(timeoutCtx, m.TypeId, m.RegionId, nowUnix)
		if err != nil {
			return err
		}
	}

	err = tx.Commit()
	if err != nil {
		return err
	}
	return nil
}

func dbReplaceOrders(ctx context.Context, orders []emd.Order) error {
	dbWrite := ctx.Value("dbWrite").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	tx, err := dbWrite.BeginTx(timeoutCtx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	_, err = tx.ExecContext(timeoutCtx, "DELETE FROM \"Order\"")
	if err != nil {
		return err
	}

	// Sometime there are two orders that have the same orderId. This rare so
	// we don't do anything special in that case.
	stmt, err := tx.PrepareContext(timeoutCtx, "INSERT INTO \"Order\" VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?)")
	if err != nil {
		return err
	}
	defer stmt.Close()

	for _, o := range orders {
		_, err = stmt.ExecContext(timeoutCtx, o.OrderId, o.RegionId, o.Duration,
			o.IsBuyOrder, o.Issued, o.LocationId, o.MinVolume, o.Price, o.Range,
			o.SystemId, o.TypeId, o.VolumeRemain, o.VolumeTotal)
		if err != nil {
			return err
		}
	}

	err = tx.Commit()
	if err != nil {
		return err
	}
	return nil
}

func dbGetTimeRecord(ctx context.Context, key string) (time.Time, error) {
	dbRead := ctx.Value("dbRead").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	var val uint64
	err := dbRead.QueryRowContext(timeoutCtx, "SELECT Time FROM TimeRecord WHERE Key = ?", key).Scan(&val)
	if err != nil {
		return time.Time{}, err
	}
	return time.Unix(int64(val), 0), nil
}

func dbSetTimeRecord(ctx context.Context, key string, val time.Time) error {
	dbWrite := ctx.Value("dbWrite").(*sql.DB)
	timeoutCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()

	_, err := dbWrite.ExecContext(timeoutCtx, "INSERT OR REPLACE INTO TimeRecord VALUES (?,?)", key, val.Unix())
	if err != nil {
		return err
	}
	return nil
}

// compareBool orders false before true, like SQLite orders 0 before 1
func compareBool(a, b bool) int {
	switch {
	case a == b:
		return 0
	case !a:
		return -1
	default:
		return 1
	}
}
