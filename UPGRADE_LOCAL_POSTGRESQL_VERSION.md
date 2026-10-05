Below is modified instruction from Claude (verified working as of PG 14/16):

---

When migrating between PostgreSQL versions, you must do a 

## **Option 1: Fresh Start (Simplest)**
If you don't need to preserve local data:

```bash
docker compose down -v  # Removes containers AND volumes
docker compose up -d    # Start with fresh PostgreSQL 16 databases
```

## **Option 2: Preserve Data (More Complex)**

If you need to keep your data, you'll need to migrate it. Here's how:

### Step 1: Revert version

Open [docker-compose.yml](docker-compose.yml) and manually revert your version. Look to git blame to see what it was previously.

### Step 2: Backup your data
```bash
docker compose exec maestro-postgresql pg_dump -U maestro maestro > maestro_backup.sql
docker compose exec temporal-postgresql pg_dump -U temporal temporal > temporal_backup.sql
docker compose down -v
```

### Step 3: Restore version

Open [docker-compose.yml](docker-compose.yml) and restore the current version that you reverted in Step 1

### Step 4: Remove old volumes and restart with new PG
```bash
docker compose up -d maestro-postgresql temporal-postgresql
# Wait for databases to initialize (about 10-15 seconds)
```

### Step 5: Restore your data
```bash
docker compose exec -T maestro-postgresql psql -U maestro maestro < maestro_backup.sql
docker compose exec -T temporal-postgresql psql -U temporal temporal < temporal_backup.sql
```

### Step 6: Start remaining services
```bash
docker compose up -d
```

---

**For local development, I'd recommend Option 1** unless you have critical local data. Your `docker-compose.yml` already has the correct PostgreSQL images configured - you just need to clear the old data volumes.