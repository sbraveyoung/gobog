all: build

.PHONY: clean build release start stop restart

clean:
	rm -f gobog
	rm -rf release

build: clean
	go build -o gobog ./src

release: build
	mkdir -p release/bin
	cp -r conf themes release
	mv gobog release/bin

start:
	nohup ./gobog >debug.log 2>&1 & echo $$! > gobog.pid

stop:
	@if [ -f gobog.pid ]; then kill $$(cat gobog.pid) && rm -f gobog.pid; fi

restart: stop start
