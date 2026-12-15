#!/bin/sh
# Runs once, on the first start of an empty data volume (postgres image behaviour).
# Applies every *.up.sql migration in order, then the dev seed files.
set -e

for f in $(ls /migrations/*.up.sql | sort); do
  echo "easyvege: applying migration $f"
  psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -f "$f"
done

for f in $(ls /seeds/*.sql 2>/dev/null | sort); do
  echo "easyvege: applying seed $f"
  psql -v ON_ERROR_STOP=1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -f "$f"
done
