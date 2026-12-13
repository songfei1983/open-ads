-- Disposable native PostgreSQL audience and persistent revocation probe.
CREATE TABLE membership (
 tenant uuid NOT NULL, namespace text NOT NULL, snapshot bigint NOT NULL,
 token bytea NOT NULL CHECK (octet_length(token)=32), segment int NOT NULL,
 PRIMARY KEY(tenant,namespace,snapshot,token,segment)
);
CREATE TABLE publication (
 tenant uuid NOT NULL, namespace text NOT NULL, snapshot bigint NOT NULL,
 PRIMARY KEY(tenant,namespace)
);
CREATE TABLE denied (
 tenant uuid NOT NULL, namespace text NOT NULL, token bytea NOT NULL,
 PRIMARY KEY(tenant,namespace,token)
);
CREATE TABLE readiness (
 singleton boolean PRIMARY KEY CHECK(singleton), epoch bigint NOT NULL, ready boolean NOT NULL
);
INSERT INTO readiness VALUES(true,1,true);
CREATE FUNCTION gate_key(uuid,text,bytea) RETURNS bigint LANGUAGE sql IMMUTABLE STRICT AS
$$ SELECT hashtextextended($1::text || ':' || $2 || ':' || encode($3,'hex'),0) $$;
CREATE FUNCTION admitted(t uuid, ns text, subject bytea, generation bigint)
RETURNS boolean LANGUAGE sql STABLE AS $$
 SELECT EXISTS (SELECT 1 FROM readiness WHERE ready AND epoch=generation)
 AND NOT EXISTS (SELECT 1 FROM denied WHERE tenant=t AND namespace=ns AND token=subject)
$$;
CREATE FUNCTION resolve(t uuid, ns text, subject bytea, generation bigint)
RETURNS SETOF int LANGUAGE sql STABLE AS $$
 SELECT segment FROM publication JOIN membership USING(tenant,namespace,snapshot)
 WHERE tenant=t AND namespace=ns AND token=subject AND admitted(t,ns,subject,generation)
$$;
